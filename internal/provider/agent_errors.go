package provider

import (
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	objectAsOptions = basetypes.ObjectAsOptions{}
	errBinding      = errors.New("the binding is not valid")
)
