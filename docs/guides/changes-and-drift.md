---
page_title: "Changes and drift"
subcategory: ""
description: |-
  How the provider handles fields the API cannot change, changes made outside Terraform, and deletes that would lose data.
---

# Changes and drift

The data API v1 can change only some fields of an object after it is created. This guide explains what the provider does with each kind of change, and why it sometimes fails a plan instead of replacing an object.

## Three kinds of fields

Each resource page has a **Lifecycle** table that puts every argument in one of three groups:

| Kind | What a change does |
|---|---|
| Changes in place | The provider updates the object. |
| Fixed at create | The plan **fails** with "Attribute cannot be changed in place". |
| Identity (name, slug, parent) | Terraform replaces the object: destroy, then create. |

A replace deletes what an object holds: a workspace's data, a project's files and jobs, a schema's tables, a volume's files. That is reasonable when you rename an object, but not when you fix a comment. So only identity fields replace; a fixed field fails the plan, and you decide what to do:

* change the field back in the configuration; or
* change it in the portal, if the portal can, and update the configuration to match; or
* recreate the object on purpose, with the new value in the configuration:

  ```shell
  terraform taint cidp_volume.landing
  terraform apply
  ```

  `terraform apply -replace=cidp_volume.landing` does **not** work here. Terraform first asks the provider to plan an update from the current object to the new configuration, and the provider fails that plan before Terraform turns it into a replace. A tainted object is planned as a new object, so the check does not apply.

  The replace deletes what the object holds. A schema with tables, or a volume with files, also needs `force_destroy = true` in the state first. Set it while the fixed field still has its old value, and apply. Then change the field, taint, and apply.

## Changes made outside Terraform

Every refresh records the object's ETag. Updates and deletes are sent with `If-Match: <etag>`:

* If someone changed the object after your last plan, the service answers `412 Precondition Failed` and the apply fails with "changed outside Terraform". Nothing is overwritten. Run `terraform plan` again; it shows the change as drift.
* If the object changed only in parts that the resource does not manage (for example another group's privileges on the same schema), the provider reads it again and retries once.

## Grants are authoritative per principal

A `cidp_grant` owns the direct privileges of **one** group on **one** securable. A privilege that group gets by hand shows up as drift and is revoked on the next apply. Privileges of other groups are never touched, so several `cidp_grant` resources, the portal and other tools can share one securable.

### Workspace viewers follow the grants

`viewer_groups` on `cidp_workspace` only seeds the workspace: each group gets `USE CATALOG`, `USE SCHEMA` and
`SELECT` on the home catalog. After that, the service counts every group that holds a grant in the catalog as a
viewer. That has two consequences:

* A `cidp_grant` for a viewer group **on the home catalog itself** is authoritative for that group there. It
  replaces the three seeded privileges with the ones it lists. If you want the seed kept, list them all, or grant
  on a schema instead.
* When that group's last grant goes, for example because its `cidp_grant` was destroyed, the service no longer
  lists it as a viewer. The provider keeps the configured `viewer_groups` in state and does not report this as a
  change, so it never blocks a plan or a destroy.

## Deletes that would lose data

| Resource | Destroy |
|---|---|
| `cidp_schema` | Refused while the schema holds tables, unless `force_destroy = true`. |
| `cidp_volume` | Refused while the volume holds files, unless `force_destroy = true`. |
| `cidp_catalog` | The service refuses unless only an empty `default` schema is left. |
| `cidp_workspace`, `cidp_project` | Deleted. |
| `cidp_job` | Removed from state only; the job stays deployed. |

`force_destroy` is read from the state, not from the configuration being destroyed. Set it, apply, and then destroy.

## Retries

The provider retries requests that are safe to repeat (reads, `PUT`, `DELETE`, and creates that carry an `Idempotency-Key`) on network errors and on `429`, `502`, `503` and `504`, with back-off that honours `Retry-After`. The key is the same on every retry, so a retried create never makes a second object. A `PATCH`, and a create the API does not key, is sent once.
