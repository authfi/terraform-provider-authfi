# authfi_group (data source)

Looks up a group of your project by its exact name and returns its id. The lookup fails when no group has that
name, or when more than one does.

## Example

```terraform
data "authfi_group" "staff" {
  name = "staff"
}

resource "authfi_application" "portal" {
  name              = "Portal"
  app_type          = "spa"
  allowed_group_ids = [data.authfi_group.staff.id]
}
```

## Schema

### Required

- `name` (String) The group's exact name.

### Read-only

- `id` (String) The group's id.
