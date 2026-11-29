package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// rollupDims are the dimensions of a notification rollup (ADR-016 §1).
func rollupDims() []ent.Field {
	return []ent.Field{
		field.UUID("application_id", uuid.UUID{}).Immutable(),
		field.UUID("environment_id", uuid.UUID{}).Immutable(),
		field.String("workflow_key").MaxLen(63).Immutable(),
		field.String("channel").MaxLen(16).Immutable(),
	}
}

// rollupCounts are the outcome counters and latency histograms. Counts are
// absolute values (the job replaces them), not increments.
func rollupCounts() []ent.Field {
	fs := []ent.Field{}
	for _, n := range []string{"accepted", "sent", "delivered", "failed", "sent_unconfirmed", "expired", "canceled", "deferred", "retrying"} {
		fs = append(fs, field.Int64(n).Default(0).NonNegative())
	}
	return append(fs,
		// Fixed log buckets in ms (ADR-016 §1); index i counts samples <= bound i.
		field.JSON("dispatch_latency", []int64{}).Optional(),
		field.JSON("delivery_latency", []int64{}).Optional(),
		field.Time("computed_at"),
	)
}

// NotificationRollupHourly is the hourly delivery rollup (kept 35 days).
type NotificationRollupHourly struct{ ent.Schema }

// Mixin of the NotificationRollupHourly.
func (NotificationRollupHourly) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the NotificationRollupHourly.
func (NotificationRollupHourly) Fields() []ent.Field {
	return append(append(rollupDims(), field.Time("hour").Immutable()), rollupCounts()...)
}

// Indexes of the NotificationRollupHourly.
func (NotificationRollupHourly) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "hour").Unique().StorageKey("notification_rollups_hourly_key"),
		index.Fields("tenant_id", "application_id", "hour"),
		index.Fields("hour"),
	}
}

// Annotations of the NotificationRollupHourly.
func (NotificationRollupHourly) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "notification_rollups_hourly"}}
}

// NotificationRollupDaily is the daily delivery rollup (kept 400 days),
// rebuilt from the hourly rows.
type NotificationRollupDaily struct{ ent.Schema }

// Mixin of the NotificationRollupDaily.
func (NotificationRollupDaily) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the NotificationRollupDaily.
func (NotificationRollupDaily) Fields() []ent.Field {
	return append(append(rollupDims(), field.Time("day").Immutable()), rollupCounts()...)
}

// Indexes of the NotificationRollupDaily.
func (NotificationRollupDaily) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "day").Unique().StorageKey("notification_rollups_daily_key"),
		index.Fields("tenant_id", "application_id", "day"),
		index.Fields("day"),
	}
}

// Annotations of the NotificationRollupDaily.
func (NotificationRollupDaily) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "notification_rollups_daily"}}
}

// ErrorRollupDaily counts failed notifications by error code per day.
type ErrorRollupDaily struct{ ent.Schema }

// Mixin of the ErrorRollupDaily.
func (ErrorRollupDaily) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the ErrorRollupDaily.
func (ErrorRollupDaily) Fields() []ent.Field {
	return append(rollupDims(),
		field.Time("day").Immutable(),
		field.String("code").MaxLen(64).Immutable(),
		field.Int64("count").Default(0).NonNegative(),
		field.Time("computed_at"),
	)
}

// Indexes of the ErrorRollupDaily.
func (ErrorRollupDaily) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "day", "code").Unique().StorageKey("error_rollups_daily_key"),
		index.Fields("tenant_id", "application_id", "day"),
		index.Fields("day"),
	}
}

// Annotations of the ErrorRollupDaily.
func (ErrorRollupDaily) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "error_rollups_daily"}}
}

// UsageDaily is billable usage per day (ADR-007), rebuilt from usage_records.
type UsageDaily struct{ ent.Schema }

// Mixin of the UsageDaily.
func (UsageDaily) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the UsageDaily.
func (UsageDaily) Fields() []ent.Field {
	return []ent.Field{
		field.Time("day").Immutable(),
		field.String("channel").MaxLen(16).Immutable(),
		field.String("credential_mode").MaxLen(16).Immutable(),
		field.String("billing_basis").MaxLen(16).Immutable(),
		field.Int64("count").Default(0).NonNegative(),
		field.Time("computed_at"),
	}
}

// Indexes of the UsageDaily.
func (UsageDaily) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "day", "channel", "credential_mode", "billing_basis").Unique().StorageKey("usage_daily_key"),
		index.Fields("day"),
	}
}

// Annotations of the UsageDaily.
func (UsageDaily) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "usage_daily"}}
}

// AlertRule is a tenant alert on the rollups (ADR-016 §9); it triggers a
// workflow of the same application when it fires or resolves. Its state
// lives on the row (one evaluator at a time: the scheduler leader).
type AlertRule struct{ ent.Schema }

// Mixin of the AlertRule.
func (AlertRule) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}, TimeMixin{}} }

// Fields of the AlertRule.
func (AlertRule) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("application_id", uuid.UUID{}).Immutable(),
		field.String("name").NotEmpty().MaxLen(200),
		field.Enum("metric").Values("failure_rate", "latency_p95", "platform_sms_remaining"),
		field.Float("threshold"),
		field.Int("window_minutes").Range(15, 1440),
		field.Int("cooldown_minutes").Range(5, 1440).Default(60),
		field.String("filter_workflow").Optional().Nillable().MaxLen(63),
		field.String("filter_channel").Optional().Nillable().MaxLen(16),
		field.String("workflow").NotEmpty().MaxLen(63),
		field.Bool("enabled").Default(true),
		field.Enum("state").Values("ok", "firing").Default("ok"),
		field.Time("last_fired_at").Optional().Nillable(),
		field.Time("last_evaluated_at").Optional().Nillable(),
		field.Float("last_value").Optional().Nillable(),
	}
}

// Indexes of the AlertRule.
func (AlertRule) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "application_id"), index.Fields("enabled")}
}

// Annotations of the AlertRule.
func (AlertRule) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "alert_rules"}}
}
