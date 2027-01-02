package mailtemplate

import (
	"fmt"

	"github.com/pangolin-framework/pangolin/security/policy"
)

const (
	PermissionRead     = "mailtemplate.read"
	PermissionWrite    = "mailtemplate.write"
	PermissionPreview  = "mailtemplate.preview"
	PermissionTestSend = "mailtemplate.test.send"
)

// RegisterPermissions registers the standard modules/mailtemplate permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return fmt.Errorf("%w: nil policy.DefinitionBuilder", ErrInvalid)
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "mailtemplate",
		DisplayName: "Mail Templates",
		Description: "Inspect, override, preview, and test-send localized email templates and layouts.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionRead,
		Group:       "mailtemplate",
		DisplayName: "Read Mail Templates",
		Description: "List and inspect registered mail templates, layouts, and overrides.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionWrite,
		Group:       "mailtemplate",
		Parent:      PermissionRead,
		DisplayName: "Write Mail Template Overrides",
		Description: "Create, update, or remove scoped mail template and layout overrides.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionPreview,
		Group:       "mailtemplate",
		Parent:      PermissionRead,
		DisplayName: "Preview Mail Templates",
		Description: "Render saved or draft mail templates with sample data.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionTestSend,
		Group:       "mailtemplate",
		Parent:      PermissionPreview,
		DisplayName: "Send Test Mail Templates",
		Description: "Render and send a test email from a saved or draft template.",
	})
	return nil
}
