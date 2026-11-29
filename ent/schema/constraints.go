package schema

// ForeignKey declares a foreign key that the migration generator
// (ent/migrate/main.go) adds to the desired schema. Keeping them here, next
// to the schemas, makes every relationship reviewable in one place.
type ForeignKey struct {
	Name       string
	Table      string
	Columns    []string
	RefTable   string
	RefColumns []string
	// OnDelete is RESTRICT unless stated ("CASCADE" or "SET NULL"):
	// deleting a parent with children fails, and the store reports a conflict.
	OnDelete string
}

// tenantOwned lists tables whose tenant_id must reference tenants(id).
var tenantOwned = []string{"memberships", "applications", "environments", "api_keys", "invitations", "brand_profiles", "policies", "workflows", "actions", "templates", "channel_credentials",
	"config_snapshots", "runs", "dispatch_outbox", "scheduled_dispatch", "idempotency_records", "platform_sms_usage", "usage_records", "vendor_events", "sender_reputation",
	"notification_rollups_hourly", "notification_rollups_daily", "error_rollups_daily", "usage_daily", "alert_rules"}

// ManualTables have hand-written DDL (range-partitioned by day, ADR-014 §1).
// The migration generator leaves them, and their daily partitions, alone.
var ManualTables = []string{"notifications", "notification_events"}

// ForeignKeys returns every foreign key in the core schema.
func ForeignKeys() []ForeignKey {
	fks := make([]ForeignKey, 0, len(tenantOwned)+5)
	for _, t := range tenantOwned {
		fks = append(fks, ForeignKey{
			Name: t + "_tenant_fk", Table: t,
			Columns: []string{"tenant_id"}, RefTable: "tenants", RefColumns: []string{"id"},
		})
	}
	return append(fks,
		ForeignKey{
			Name: "memberships_user_fk", Table: "memberships",
			Columns: []string{"user_id"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "CASCADE", // deleting a user removes their memberships
		},
		// Composite keys: a child can only reference a parent in the same tenant.
		ForeignKey{
			Name: "environments_application_fk", Table: "environments",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
		},
		ForeignKey{
			Name: "api_keys_environment_fk", Table: "api_keys",
			Columns:    []string{"tenant_id", "application_id", "environment_id"},
			RefTable:   "environments",
			RefColumns: []string{"tenant_id", "application_id", "id"},
		},
		// Overrides belong to an application of the same tenant and go with it.
		ForeignKey{
			Name: "brand_profiles_application_fk", Table: "brand_profiles",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
			OnDelete: "CASCADE",
		},
		// Alert rules belong to an application of the same tenant and go with it.
		ForeignKey{
			Name: "alert_rules_application_fk", Table: "alert_rules",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "policies_application_fk", Table: "policies",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
			OnDelete: "CASCADE",
		},
		// Workflows block deleting their application (409, like environments);
		// actions and templates go with their workflow.
		ForeignKey{
			Name: "workflows_application_fk", Table: "workflows",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
		},
		ForeignKey{
			Name: "actions_workflow_fk", Table: "actions",
			Columns: []string{"tenant_id", "workflow_id"}, RefTable: "workflows", RefColumns: []string{"tenant_id", "id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "templates_action_fk", Table: "templates",
			Columns: []string{"tenant_id", "action_id"}, RefTable: "actions", RefColumns: []string{"tenant_id", "id"},
			OnDelete: "CASCADE",
		},
		// Credentials block deleting their application or environment (delete
		// them first, audited) rather than disappearing with it.
		ForeignKey{
			Name: "channel_credentials_application_fk", Table: "channel_credentials",
			Columns: []string{"tenant_id", "application_id"}, RefTable: "applications", RefColumns: []string{"tenant_id", "id"},
		},
		ForeignKey{
			Name: "channel_credentials_environment_fk", Table: "channel_credentials",
			Columns:    []string{"tenant_id", "application_id", "environment_id"},
			RefTable:   "environments",
			RefColumns: []string{"tenant_id", "application_id", "id"},
		},
		// A run's snapshot can't be deleted while the run exists.
		ForeignKey{
			Name: "runs_snapshot_fk", Table: "runs",
			Columns: []string{"tenant_id", "snapshot_hash"}, RefTable: "config_snapshots", RefColumns: []string{"tenant_id", "hash"},
		},
		ForeignKey{
			Name: "sessions_user_fk", Table: "sessions",
			Columns: []string{"user_id"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "email_tokens_user_fk", Table: "email_tokens",
			Columns: []string{"user_id"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "user_identities_user_fk", Table: "user_identities",
			Columns: []string{"user_id"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "oauth_states_link_user_fk", Table: "oauth_states",
			Columns: []string{"link_user_id"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "invitations_invited_by_fk", Table: "invitations",
			Columns: []string{"invited_by"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "SET NULL", // keep the invitation record if the inviter is deleted
		},
		ForeignKey{
			Name: "invitations_accepted_by_fk", Table: "invitations",
			Columns: []string{"accepted_by"}, RefTable: "users", RefColumns: []string{"id"},
			OnDelete: "SET NULL",
		},
		ForeignKey{
			Name: "operator_sessions_operator_fk", Table: "operator_sessions",
			Columns: []string{"operator_id"}, RefTable: "operators", RefColumns: []string{"id"},
			OnDelete: "CASCADE",
		},
		ForeignKey{
			Name: "audit_events_tenant_fk", Table: "audit_events",
			Columns: []string{"tenant_id"}, RefTable: "tenants", RefColumns: []string{"id"},
		},
	)
}
