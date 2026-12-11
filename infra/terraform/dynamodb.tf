# The single table. Every entity in an archive shares pk = ARCH#<archiveId>,
# so one Query gets the archive and begins_with(sk, ...) selects an entity
# type:
#
#   ARCH#<aid> / META                      the archive itself
#   ARCH#<aid> / MEMBER#<accountId>        membership + role
#   ACCT#<accountId> / ARCH#<aid>          mirror, so "my archives" needs no GSI
#   ARCH#<aid> / ITEM#<itemId>             an item, files embedded
#   ARCH#<aid> / PERSON#<id>, PLACE#<id>
#   ARCH#<aid> / REL#<from>#<type>#<to>    family-tree edges
#   IDEM#<key> / META                      idempotency records (TTL'd)
#
# Only pk/sk and the GSI keys are declared here. DynamoDB is schemaless for
# every other attribute, which is exactly what lets new item types ship
# without a migration.
# Every secondary index's INCLUDE list, in one place so the precondition on
# the table can check them. DynamoDB refuses more than 20 per index, and it
# refuses at apply time - after Terraform has already deleted the old index
# to change it. That is exactly how adding a 21st attribute once left
# production with no spine. Checking here makes it a failed plan on the PR.
locals {
  gsi_projections = {
    gsi1 = local.gsi1_attributes
    gsi2 = local.gsi2_attributes
  }

  # Legacy: being replaced by gsi2. Do not add to this list.
  gsi1_attributes = [
    "typeId",
    "typeVersion",
    "title",
    "date",
    "dateNormalized",
    "location",
    "h3r6",
    "placeId",
    "tags",
    "subjects",
    "capabilities",
    "coverFileId",
    "coverKey",
    "coverContentType",
    "coverW",
    "coverH",
    "fileCount",
    "createdAt",
    "updatedAt",
    "version",
  ]

  # The whole card as one map (internal/store/card.go). A new card field is
  # a code change; this list should never need to change again.
  gsi2_attributes = ["card"]
}

resource "aws_dynamodb_table" "archive" {
  name         = var.dynamodb_table_name
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "pk"
  range_key    = "sk"

  attribute {
    name = "pk"
    type = "S"
  }

  attribute {
    name = "sk"
    type = "S"
  }

  attribute {
    name = "gsi1pk"
    type = "S"
  }

  attribute {
    name = "gsi1sk"
    type = "S"
  }

  # GSI1 is "the spine": gsi1pk = ARCH#<aid>#ITEM, gsi1sk = <dateSort>#<itemId>.
  #
  # The INCLUDE projection is the load-bearing decision in this whole design.
  # Because it carries tags, subjects, placeId, typeId, capabilities, the date
  # fields and the coordinates, ONE narrow Query answers filtering, faceting,
  # timeline layout, map pins and sorted pagination without ever reading the
  # base table. The base table is touched only for item detail.
  #
  # Every projected attribute is common metadata, never type-specific - which
  # is why adding an item type never requires an index change.
  #
  # "subjects" is a single list of {id, kind, name} rather than parallel
  # personIds/personNames/animalIds arrays. People and pets are one entity
  # with a kind, so one attribute serves every kind there will ever be -
  # adding vehicles or organisations later needs no index change, and neither
  # does adding a field to each entry (a "photographer" vs "depicted" role,
  # say).
  #
  # Note the projection list is the one thing here that cannot be altered in
  # place: DynamoDB requires deleting and rebuilding an index to change it.
  # That is minutes of backfill at this size, not a migration - but it is why
  # this list got a second look before the first apply.
  global_secondary_index {
    name            = "gsi1"
    hash_key        = "gsi1pk"
    range_key       = "gsi1sk"
    projection_type = "INCLUDE"

    # DynamoDB projects TOP-LEVEL attributes only, so anything nested travels
    # inside its parent map: "dateNormalized" carries the sort key, bounds,
    # precision and band tier; "location" carries lat, lon and confidence.
    # Listing those inner fields individually would silently project nothing.
    non_key_attributes = local.gsi1_attributes
  }

  # gsi2 is what the spine reads. Same keys as gsi1, but it projects only
  # the item's `card` map, so adding a field to the card never touches the
  # index - no rebuild, no downtime, no 20-attribute ceiling.
  #
  # Added alongside gsi1 rather than changing gsi1 in place, because a
  # changed projection is a delete-then-create and the spine would be down in
  # between. Once gsi2 is serving, gsi1 is removed by hand (CI refuses to
  # remove an index).
  global_secondary_index {
    name               = "gsi2"
    hash_key           = "gsi1pk"
    range_key          = "gsi1sk"
    projection_type    = "INCLUDE"
    non_key_attributes = local.gsi2_attributes
  }

  # Reaps abandoned drafts and expired idempotency records for free. Items
  # that get committed have this attribute removed rather than extended.
  ttl {
    attribute_name = "expiresAt"
    enabled        = true
  }

  # This is an archive - the entire product promise is that things put here
  # stay here. Both of these are cheap insurance against a bad deploy or a
  # mistyped destroy.
  point_in_time_recovery {
    enabled = true
  }

  deletion_protection_enabled = true

  lifecycle {
    prevent_destroy = true

    precondition {
      condition     = alltrue([for name, attrs in local.gsi_projections : length(attrs) <= 20])
      error_message = "A secondary index projects more than 20 non-key attributes, which DynamoDB rejects only after deleting the index. Add the field to the item's card map instead (see internal/store/card.go)."
    }
  }
}
