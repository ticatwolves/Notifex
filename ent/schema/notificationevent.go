package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"github.com/google/uuid"
)

// NotificationEvent is one entry of a notification's timeline. Partitioned by
// day like notifications (hand-written DDL, skipped by ent migrations).
// detail is redacted: never payload, rendered content or raw recipients.
type NotificationEvent struct{ ent.Schema }

// Mixin of the NotificationEvent.
func (NotificationEvent) Mixin() []ent.Mixin { return []ent.Mixin{TenantMixin{}} }

// Fields of the NotificationEvent.
func (NotificationEvent) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("id", uuid.UUID{}).Immutable(),
		field.Time("created_at").Immutable(),
		field.UUID("notification_id", uuid.UUID{}).Immutable(),
		field.String("type").NotEmpty().MaxLen(32).Immutable(),
		field.JSON("detail", map[string]any{}).Optional().Immutable(),
		// Rollup dimensions (ADR-016 §2): copied from the notification so a
		// rollup is a single-table aggregation. NULL on rows written before
		// Phase 5.
		field.UUID("application_id", uuid.UUID{}).Optional().Nillable().Immutable(),
		field.UUID("environment_id", uuid.UUID{}).Optional().Nillable().Immutable(),
		field.String("workflow_key").Optional().Nillable().MaxLen(63).Immutable(),
		field.String("channel").Optional().Nillable().MaxLen(16).Immutable(),
	}
}

// Annotations of the NotificationEvent.
func (NotificationEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Skip: true}}
}
