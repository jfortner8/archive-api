package media

import (
	"encoding/binary"
	"image"
)

// Orientation is the EXIF orientation tag (0x0112): how the stored pixels
// must be turned to be shown the right way up. 1 is "as stored".
//
// Phones mostly do not rotate the pixels of a portrait photo; they store
// them sideways and set this tag. Browsers honour it when showing an
// original, but image.Decode ignores it, so without this the derivatives
// came out sideways with width and height swapped - and a spot tag placed on
// the `full` variant would land somewhere else on the original.
type Orientation int

const OrientationNormal Orientation = 1

// swapsAxes reports whether the displayed image is the stored one turned a
// quarter, so its width is the stored height.
func (o Orientation) swapsAxes() bool { return o >= 5 && o <= 8 }

// ReadOrientation finds the orientation tag in a JPEG's EXIF block, or in a
// TIFF's first IFD. Anything else, or anything malformed, is normal: a
// misread tag must never stop derivatives being made.
func ReadOrientation(raw []byte) Orientation {
	var o Orientation
	switch {
	case len(raw) >= 4 && raw[0] == 0xFF && raw[1] == 0xD8:
		o = jpegOrientation(raw)
	case len(raw) >= 4 && (string(raw[:4]) == "II*\x00" || string(raw[:4]) == "MM\x00*"):
		o = tiffOrientation(raw)
	}
	if o < 1 || o > 8 {
		return OrientationNormal
	}
	return o
}

// jpegOrientation walks the marker segments up to the image data looking
// for APP1 "Exif".
func jpegOrientation(raw []byte) Orientation {
	pos := 2
	for pos+4 <= len(raw) {
		if raw[pos] != 0xFF {
			return OrientationNormal
		}
		marker := raw[pos+1]
		switch {
		case marker == 0xFF: // fill byte
			pos++
			continue
		case marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			pos += 2 // standalone markers, no length
			continue
		case marker == 0xDA || marker == 0xD9:
			// Start of scan or end of image: EXIF always comes before.
			return OrientationNormal
		}

		length := int(binary.BigEndian.Uint16(raw[pos+2 : pos+4]))
		if length < 2 || pos+2+length > len(raw) {
			return OrientationNormal
		}
		segment := raw[pos+4 : pos+2+length]
		if marker == 0xE1 && len(segment) >= 6 && string(segment[:6]) == "Exif\x00\x00" {
			return tiffOrientation(segment[6:])
		}
		pos += 2 + length
	}
	return OrientationNormal
}

// tiffOrientation reads tag 0x0112 from the first IFD of a TIFF structure,
// which is what both a TIFF file and a JPEG's EXIF block are.
func tiffOrientation(tiff []byte) Orientation {
	if len(tiff) < 8 {
		return OrientationNormal
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return OrientationNormal
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return OrientationNormal
	}

	ifd := int(order.Uint32(tiff[4:8]))
	if ifd < 8 || ifd+2 > len(tiff) {
		return OrientationNormal
	}
	entries := int(order.Uint16(tiff[ifd : ifd+2]))
	for i := 0; i < entries; i++ {
		entry := ifd + 2 + i*12
		if entry+12 > len(tiff) {
			return OrientationNormal
		}
		if order.Uint16(tiff[entry:entry+2]) != 0x0112 {
			continue
		}
		// Type 3 is SHORT; a count of one fits in the value field, left
		// aligned, so the first two bytes hold it in the file's byte order.
		if order.Uint16(tiff[entry+2:entry+4]) != 3 {
			return OrientationNormal
		}
		return Orientation(order.Uint16(tiff[entry+8 : entry+10]))
	}
	return OrientationNormal
}

// orient returns img turned the right way up for orientation o.
//
// It is applied to each rendered rung rather than to the decoded original.
// The result is the same - scaling and a quarter turn commute, and Fit is
// symmetric in width and height - but turning a 1600-pixel rung is a small
// copy where turning a 20-megapixel scan would hold a second full-size copy
// in memory.
func orient(img *image.RGBA, o Orientation) *image.RGBA {
	if o == OrientationNormal {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o.swapsAxes() {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))

	for dy := 0; dy < dh; dy++ {
		for dx := 0; dx < dw; dx++ {
			// For each displayed pixel, the stored pixel it comes from.
			var sx, sy int
			switch o {
			case 2: // mirrored left-right
				sx, sy = w-1-dx, dy
			case 3: // upside down
				sx, sy = w-1-dx, h-1-dy
			case 4: // mirrored top-bottom
				sx, sy = dx, h-1-dy
			case 5: // transposed
				sx, sy = dy, dx
			case 6: // needs a quarter turn clockwise
				sx, sy = dy, h-1-dx
			case 7: // transversed
				sx, sy = w-1-dy, h-1-dx
			case 8: // needs a quarter turn anticlockwise
				sx, sy = w-1-dy, dx
			default:
				sx, sy = dx, dy
			}
			si := img.PixOffset(b.Min.X+sx, b.Min.Y+sy)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], img.Pix[si:si+4])
		}
	}
	return dst
}
