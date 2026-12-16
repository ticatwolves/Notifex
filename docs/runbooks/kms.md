# KMS: tenant data key errors

**Alarm:** `notifex-<env>-dek-unwrap-errors-<service>` (page). A service
failed to unwrap a tenant's data key with the tenant-data CMK. Every
tenant's sensitive columns (payloads, recipients, credential secrets) are
encrypted under that tenant's data key (ADR-006), so the tenant's accepts
and sends fail until it unwraps again.

## Diagnose

The error in the service's log says which:

| Error | Meaning | Action |
|---|---|---|
| `kms: decrypt: … ThrottlingException` | KMS request quota | Transient; the data-key cache absorbs most calls. Raise the quota if it repeats. |
| `kms: decrypt: … DisabledException` / `KMSInvalidStateException` | The CMK is disabled or pending deletion | **Re-enable it at once** (below). Every tenant is affected. |
| `kms: decrypt: … AccessDeniedException` | The task role lost its grant, or the encryption context's `purpose` doesn't match | Check `iam-tasks` was not changed by hand; re-apply Terraform. |
| `ErrDecrypt` | A wrapped key that doesn't authenticate: tampered, or copied from another tenant | Security incident: the wrapped key is bound to its tenant by the encryption context. Preserve the row and CloudTrail, then escalate. |
| `ErrDataKeyDestroyed` | The tenant was deleted (crypto-shred) | Expected for deleted tenants; sends fail permanently by design. |

CloudTrail shows every `Decrypt` with its encryption context
(`purpose`, `tenant_id`), so you can see which tenant and which role.

## Re-enable a disabled key

```bash
aws kms describe-key --key-id alias/notifex-<env>-tenant-data
aws kms enable-key --key-id <key id>
# If it is pending deletion (7-30 days), cancel first:
aws kms cancel-key-deletion --key-id <key id>
aws kms enable-key --key-id <key id>
```

A key deleted after its waiting period can't be recovered: every tenant's
encrypted data is lost. The key has a 30-day deletion window and the
account administers it (secrets-kms); deleting it is never part of
operations.
