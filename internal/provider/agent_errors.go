package provider

import (
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	objectAsOptions = basetypes.ObjectAsOptions{}
	errBinding      = errors.New("the binding is not valid")
)

// errAgentsPermission explains a refused registration in the customer's terms.
type errAgentsPermission struct{ cause error }

func (e errAgentsPermission) Error() string {
	return "AuthFI refused the registration. Give the identity Terraform signs in as permission to manage agents, then run Terraform again.\n\n" +
		e.cause.Error()
}
