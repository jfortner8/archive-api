#!/usr/bin/env python3
"""Refuse a Terraform plan that removes or changes a DynamoDB secondary index.

Reads `terraform show -json <plan>` on stdin. Exits 1, naming each index, if
any index that exists today is missing or different in the planned state.

The apply job already refuses plans that delete or replace a resource, but an
index change does not show up as either: Terraform reports the table as
"updated in-place" while DynamoDB deletes the index and builds a new one.
During that rebuild, which can take minutes, every query against the index
fails. If the new index is rejected, as it was when gsi1's projection went
past DynamoDB's 20-attribute limit, nothing replaces the old one. That is how
one merge once left production with no spine. Adding a brand-new index is
allowed, since it touches nothing already serving.
"""
import json
import sys


def shape(index):
    return {
        "hash_key": index.get("hash_key"),
        "range_key": index.get("range_key"),
        "projection_type": index.get("projection_type"),
        "non_key_attributes": sorted(index.get("non_key_attributes") or []),
    }


def unsafe_changes(plan):
    problems = []
    for change in plan.get("resource_changes") or []:
        if change.get("type") != "aws_dynamodb_table":
            continue
        before = (change.get("change") or {}).get("before") or {}
        after = (change.get("change") or {}).get("after") or {}
        planned = {i["name"]: i for i in after.get("global_secondary_index") or []}
        for index in before.get("global_secondary_index") or []:
            name = index["name"]
            if name not in planned:
                problems.append(f"{change['address']}: removes index {name}")
            elif shape(planned[name]) != shape(index):
                problems.append(f"{change['address']}: changes index {name}, which DynamoDB does by deleting and rebuilding it")
    return problems


def main():
    # --warn is for the pull request's plan, where a deliberate index change
    # (removing gsi1 once gsi2 serves, say) should be flagged to the
    # reviewer rather than fail the check. The apply job runs without it.
    warn = "--warn" in sys.argv[1:]
    problems = unsafe_changes(json.load(sys.stdin))
    for problem in problems:
        if warn:
            print(f"::warning::{problem}. CI will not apply this; it has to be applied by hand.")
        else:
            print(f"::error::{problem}. Not applying automatically; apply it by hand when the outage is acceptable.")
    return 0 if warn or not problems else 1


if __name__ == "__main__":
    sys.exit(main())
