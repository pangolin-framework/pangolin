// Package notification bridges modules/approval and modules/notification so
// task assignment and outcome notices persist atomically inside the approval UOW.
package notification

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/approval"
	"github.com/pangolin-framework/pangolin/modules/notification"
)

func NotifyTaskAssigned(ctx context.Context, svc *notification.Service, task approval.Task) error {
	_, _, err := svc.Publish(ctx, notification.PublishRequest{
		Recipient: task.Assignee,
		Category:  "approval.task_assigned",
		Title:     "Approval task pending",
		Summary:   task.RequestID + " (" + task.Stage + ")",
	})
	return err
}
