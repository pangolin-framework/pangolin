package mail

import (
	"fmt"

	"github.com/pangolin-framework/pangolin/security/policy"
)

const (
	// PermissionSend authorizes sending outbound email through modules/mail.
	PermissionSend = "mail.send"
	// PermissionSettingsRead authorizes viewing redacted mail/SMTP settings.
	PermissionSettingsRead = "mail.settings.read"
	// PermissionSettingsWrite authorizes updating mail/SMTP settings.
	PermissionSettingsWrite = "mail.settings.write"
	// PermissionLogsRead authorizes listing and inspecting mail delivery records.
	PermissionLogsRead = "mail.logs.read"
	// PermissionTestSend authorizes triggering an SMTP test email.
	PermissionTestSend = "mail.test.send"
)

// RegisterPermissions registers the standard modules/mail permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return fmt.Errorf("%w: nil policy.DefinitionBuilder", ErrInvalid)
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "mail",
		DisplayName: "Mail",
		Description: "Configure SMTP delivery, send emails, and inspect delivery logs.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionSend,
		Group:       "mail",
		DisplayName: "Send Mail",
		Description: "Send or enqueue outbound transactional emails.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionSettingsRead,
		Group:       "mail",
		DisplayName: "Read Mail Settings",
		Description: "Inspect redacted SMTP and default sender settings.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionSettingsWrite,
		Group:       "mail",
		Parent:      PermissionSettingsRead,
		DisplayName: "Write Mail Settings",
		Description: "Update SMTP and default sender settings.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionLogsRead,
		Group:       "mail",
		DisplayName: "Read Mail Delivery Logs",
		Description: "List and inspect outbound email delivery metadata.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionTestSend,
		Group:       "mail",
		Parent:      PermissionSend,
		DisplayName: "Send Test Mail",
		Description: "Send a diagnostic test email using active SMTP settings.",
	})
	return nil
}
