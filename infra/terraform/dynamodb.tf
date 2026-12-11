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
# to change it. That is exactly how adding a 21st attribute to gsi1 once left
# production with no spine. Checking here makes it a failed plan on the PR.
locals {
  gsi_projections = {
    gsi2 = local.gsi2_attributes
  }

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

  # gsi2 is "the spine": gsi1pk = ARCH#<aid>#ITEM, gsi1sk = <dateSort>#<itemId>.
  # (The key attributes keep their gsi1 names: renaming them would mean
  # rewriting every item for no benefit.)
  #
  # It projects one attribute, `card` - the item's whole ItemCard as a map.
  # ONE narrow Query therefore answers filtering, faceting, timeline layout,
  # map pins and sorted pagination without reading the base table, which is
  # touched only for item detail. Filtering happens in Go, never in
  # DynamoDB, so nothing needs the card's fields projected one by one.
  #
  # Why one map rather than a list of attributes: an INCLUDE list is capped
  # at 20, and changing it deletes and rebuilds the index. gsi1 listed the
  # card's attributes individually; adding a 21st took it down. With the card
  # as a single attribute, adding a field to it never touches the index.
  #
  # Never change this block in place. CI refuses to apply a plan that alters
  # or removes an existing index (infra/scripts/check_index_changes.py).
  # If an index really must change, add a new one alongside, move the code to
  # it, then remove the old one by hand.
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
