package trigger

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/store"
)

// WorkflowInfo is a workflow as its callers see it (ADR-018): what they
// need before triggering, with no ids or template content.
type WorkflowInfo struct {
	Key                string
	Name               string
	Description        string
	Status             store.WorkflowStatus
	PayloadSchema      map[string]any
	Channels           []string // of enabled actions, in action order
	ExposedToTerraform bool
}

// DescribeWorkflow returns the workflow with this key in the key's
// application. A terraform key gets ErrWorkflowNotExposed for a workflow
// that isn't exposed, as Accept does, so a plan fails before any send.
func (s *Service) DescribeWorkflow(ctx context.Context, p auth.Principal, key string) (WorkflowInfo, error) {
	wf, err := s.st.Workflows().GetByKey(ctx, p.TenantID, p.ApplicationID, key)
	if errors.Is(err, store.ErrNotFound) {
		return WorkflowInfo{}, ErrWorkflowNotFound
	}
	if err != nil {
		return WorkflowInfo{}, fmt.Errorf("describe workflow: %w", err)
	}
	if p.Terraform() && !wf.ExposedToTerraform {
		return WorkflowInfo{}, ErrWorkflowNotExposed
	}
	acts, err := s.st.Actions().ListForWorkflows(ctx, p.TenantID, []uuid.UUID{wf.ID})
	if err != nil {
		return WorkflowInfo{}, fmt.Errorf("describe workflow: %w", err)
	}
	channels := []string{}
	for _, a := range acts[wf.ID] {
		if a.Enabled {
			channels = append(channels, a.Channel)
		}
	}
	return WorkflowInfo{
		Key: wf.Key, Name: wf.Name, Description: wf.Description, Status: wf.Status,
		PayloadSchema: wf.PayloadSchema, Channels: channels, ExposedToTerraform: wf.ExposedToTerraform,
	}, nil
}
