package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// VendorEvent is one normalized delivery receipt (ADR-015 §1). It dedupes
// vendor retries and parks receipts that arrive before the dispatcher has
// recorded `sent`. Only normalized fields are kept: never the raw body.
type VendorEvent struct{ ent.Schema }

// Mixin of the VendorEvent.
func (VendorEvent) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the VendorEvent.
func (VendorEvent) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("provider").Values("ses", "sendgrid", "twilio", "whatsapp").Immutable(),
		field.String("vendor_event_id").NotEmpty().MaxLen(256).Immutable(),
		field.UUID("notification_id", uuid.UUID{}).Immutable(),
		field.Enum("type").Values("delivered", "bounced", "complained", "soft_bounced", "deferred", "sent", "opened", "read").Immutable(),
		field.String("code").Default("").MaxLen(64).Immutable(),
		field.Time("occurred_at").Immutable(),
		field.Enum("state").Values("applied", "parked", "ignored", "dropped").Default("parked"),
		field.Int("attempts").Default(0).NonNegative(),
		field.Time("received_at").Immutable(),
		field.Time("updated_at"),
	}
}

// Indexes of the VendorEvent.
func (VendorEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "provider", "vendor_event_id").Unique(),
		index.Fields("received_at").Annotations(entsql.IndexWhere("state = 'parked'")).StorageKey("vendor_events_parked"),
		index.Fields("received_at").StorageKey("vendor_events_received"),
	}
}

// Annotations of the VendorEvent.
func (VendorEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "vendor_events"}}
}

// SenderReputation counts platform-channel outcomes per tenant per hour
// (ADR-015 §6); the reputation job sums the last 24 buckets.
type SenderReputation struct{ ent.Schema }

// Mixin of the SenderReputation.
func (SenderReputation) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TenantMixin{}} }

// Fields of the SenderReputation.
func (SenderReputation) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("channel").Values("email").Immutable(),
		field.Time("hour").Immutable(),
		field.Int("sends").Default(0).NonNegative(),
		field.Int("bounces").Default(0).NonNegative(),
		field.Int("complaints").Default(0).NonNegative(),
	}
}

// Indexes of the SenderReputation.
func (SenderReputation) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "channel", "hour").Unique(), index.Fields("hour")}
}

// Annotations of the SenderReputation.
func (SenderReputation) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "sender_reputation"},
		entsql.Checks(map[string]string{"sender_reputation_counts_nonneg": "sends >= 0 AND bounces >= 0 AND complaints >= 0"}),
	}
}
