package kms_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awskms "github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/crypto/cryptotest"
	"github.com/ticatwolves/notifex/internal/crypto/kms"
)

// ---- unit tests against a fake client

const arnA = "arn:aws:kms:ap-south-1:111122223333:key/aaaaaaaa-0000-0000-0000-000000000001"

type fake struct {
	mu       sync.Mutex
	md       *types.KeyMetadata
	descErr  error
	genOut   *awskms.GenerateDataKeyOutput
	decOut   *awskms.DecryptOutput
	decErr   error
	genIn    *awskms.GenerateDataKeyInput
	decIn    *awskms.DecryptInput
	decCalls int
}

func enabled(arn string) *types.KeyMetadata {
	return &types.KeyMetadata{Arn: aws.String(arn), Enabled: true, KeyState: types.KeyStateEnabled,
		KeyUsage: types.KeyUsageTypeEncryptDecrypt, KeySpec: types.KeySpecSymmetricDefault}
}

func (f *fake) DescribeKey(context.Context, *awskms.DescribeKeyInput, ...func(*awskms.Options)) (*awskms.DescribeKeyOutput, error) {
	if f.descErr != nil {
		return nil, f.descErr
	}
	return &awskms.DescribeKeyOutput{KeyMetadata: f.md}, nil
}

func (f *fake) GenerateDataKey(_ context.Context, in *awskms.GenerateDataKeyInput, _ ...func(*awskms.Options)) (*awskms.GenerateDataKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.genIn = in
	return f.genOut, nil
}

func (f *fake) Decrypt(_ context.Context, in *awskms.DecryptInput, _ ...func(*awskms.Options)) (*awskms.DecryptOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decIn = in
	f.decCalls++
	return f.decOut, f.decErr
}

func TestNewValidatesTheKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	disabled := enabled(arnA)
	disabled.Enabled, disabled.KeyState = false, types.KeyStateDisabled
	pending := enabled(arnA)
	pending.KeyState = types.KeyStatePendingDeletion
	asym := enabled(arnA)
	asym.KeySpec = types.KeySpecRsa2048
	signing := enabled(arnA)
	signing.KeyUsage = types.KeyUsageTypeSignVerify
	for _, tc := range []struct {
		name string
		f    *fake
		id   string
		prev []string
	}{
		{"empty key id", &fake{md: enabled(arnA)}, " ", nil},
		{"describe fails (no permission)", &fake{descErr: errors.New("AccessDenied")}, "alias/x", nil},
		{"no metadata", &fake{}, "alias/x", nil},
		{"disabled", &fake{md: disabled}, "alias/x", nil},
		{"pending deletion", &fake{md: pending}, "alias/x", nil},
		{"asymmetric", &fake{md: asym}, "alias/x", nil},
		{"signing key", &fake{md: signing}, "alias/x", nil},
		{"previous given as an alias", &fake{md: enabled(arnA)}, "alias/x", []string{"arn:aws:kms:ap-south-1:111122223333:alias/old"}},
		{"previous not an ARN", &fake{md: enabled(arnA)}, "alias/x", []string{"old-key"}},
	} {
		_, err := kms.New(ctx, tc.f, tc.id, tc.prev...)
		assert.Error(t, err, tc.name)
	}
	p, err := kms.New(ctx, &fake{md: enabled(arnA)}, "alias/notifex-tenant-data")
	require.NoError(t, err)
	assert.Equal(t, arnA, p.KeyARN(), "an alias resolves to the key ARN")
}

func TestGenerateUsesTheResolvedKeyAndContext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pt := make([]byte, crypto.DEKSize)
	f := &fake{md: enabled(arnA), genOut: &awskms.GenerateDataKeyOutput{Plaintext: pt, CiphertextBlob: []byte("blob"), KeyId: aws.String(arnA)}}
	p, err := kms.New(ctx, f, "alias/notifex-tenant-data")
	require.NoError(t, err)
	ec := crypto.TenantContext("t1")
	dk, err := p.GenerateDataKey(ctx, ec)
	require.NoError(t, err)
	assert.Equal(t, arnA, dk.KeyID, "the DEK records the ARN, never the alias")
	assert.Equal(t, arnA, aws.ToString(f.genIn.KeyId))
	assert.Equal(t, types.DataKeySpecAes256, f.genIn.KeySpec)
	assert.Equal(t, map[string]string(ec), f.genIn.EncryptionContext)

	f.genOut = &awskms.GenerateDataKeyOutput{Plaintext: make([]byte, 16), CiphertextBlob: []byte("blob")}
	_, err = p.GenerateDataKey(ctx, ec)
	assert.Error(t, err, "a short key is refused")
}

func TestUnwrapErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const arnOld = "arn:aws:kms:ap-south-1:111122223333:key/aaaaaaaa-0000-0000-0000-000000000000"
	f := &fake{md: enabled(arnA)}
	p, err := kms.New(ctx, f, arnA, arnOld)
	require.NoError(t, err)
	ec := crypto.TenantContext("t1")

	_, err = p.Unwrap(ctx, []byte("blob"), "arn:aws:kms:ap-south-1:999999999999:key/other", ec)
	assert.ErrorIs(t, err, crypto.ErrUnknownKey)
	assert.Zero(t, f.decCalls, "an unaccepted key never reaches KMS")

	f.decOut = &awskms.DecryptOutput{Plaintext: make([]byte, crypto.DEKSize)}
	_, err = p.Unwrap(ctx, []byte("blob"), arnOld, ec)
	require.NoError(t, err, "a previous CMK still unwraps")
	assert.Equal(t, arnOld, aws.ToString(f.decIn.KeyId), "KMS is told which key to use")
	assert.Equal(t, map[string]string(ec), f.decIn.EncryptionContext)

	for name, e := range map[string]error{
		"invalid ciphertext": &types.InvalidCiphertextException{Message: aws.String("x")},
		"incorrect key":      &types.IncorrectKeyException{Message: aws.String("x")},
	} {
		f.decErr = e
		_, err = p.Unwrap(ctx, []byte("blob"), arnA, ec)
		assert.ErrorIs(t, err, crypto.ErrDecrypt, name)
	}
	for name, e := range map[string]error{
		"throttled":    &types.LimitExceededException{Message: aws.String("x")},
		"disabled key": &types.DisabledException{Message: aws.String("x")},
		"network":      errors.New("dial tcp: i/o timeout"),
	} {
		f.decErr = e
		_, err = p.Unwrap(ctx, []byte("blob"), arnA, ec)
		require.Error(t, err, name)
		assert.NotErrorIs(t, err, crypto.ErrDecrypt, "%s is operational, not a bad ciphertext", name)
		assert.ErrorIs(t, err, e, name)
	}

	f.decErr = nil
	f.decOut = &awskms.DecryptOutput{Plaintext: make([]byte, 16)}
	_, err = p.Unwrap(ctx, []byte("blob"), arnA, ec)
	assert.ErrorIs(t, err, crypto.ErrDecrypt, "a short key is refused")
	_, err = p.Unwrap(ctx, nil, arnA, ec)
	assert.ErrorIs(t, err, crypto.ErrDecrypt, "an empty blob is refused")
}

// ---- integration tests against local-kms (an emulator; never real KMS)

// localKMSImage is nsmithuk/local-kms:3, pinned.
const localKMSImage = "nsmithuk/local-kms@sha256:360d7377b6f3687c89a622236791e4fa3f7316366267b437829edbdfa8a5fc60"

var (
	kmsOnce     sync.Once
	kmsEndpoint string
	kmsErr      error
)

func localKMS(t *testing.T) *awskms.Client {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: needs Docker/local-kms (run without -short)")
	}
	kmsOnce.Do(func() {
		if e := os.Getenv("NOTIFEX_TEST_KMS_ENDPOINT"); e != "" {
			kmsEndpoint = e
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Image: localKMSImage, ExposedPorts: []string{"8080/tcp"},
				WaitingFor: wait.ForListeningPort("8080/tcp").WithStartupTimeout(time.Minute),
			},
			Started: true,
		})
		if err != nil {
			kmsErr = err
			return
		}
		ep, err := c.PortEndpoint(ctx, "8080/tcp", "http")
		kmsEndpoint, kmsErr = ep, err
	})
	if kmsErr != nil {
		t.Fatalf("local-kms: %v", kmsErr)
	}
	return awskms.New(awskms.Options{
		Region: "ap-south-1", BaseEndpoint: aws.String(kmsEndpoint),
		Credentials: credentials.NewStaticCredentialsProvider("local", "local", ""),
	})
}

// newKey creates a symmetric key with an alias and returns both.
func newKey(t *testing.T, c *awskms.Client) (arn, alias string) {
	t.Helper()
	ctx := context.Background()
	out, err := c.CreateKey(ctx, &awskms.CreateKeyInput{Description: aws.String("notifex test tenant-data")})
	require.NoError(t, err)
	alias = "alias/notifex-test-" + uuid.NewString()[:8]
	_, err = c.CreateAlias(ctx, &awskms.CreateAliasInput{AliasName: aws.String(alias), TargetKeyId: out.KeyMetadata.KeyId})
	require.NoError(t, err)
	return aws.ToString(out.KeyMetadata.Arn), alias
}

func TestKMSConformance(t *testing.T) {
	t.Parallel()
	c := localKMS(t)
	_, alias := newKey(t, c)
	p, err := kms.New(context.Background(), c, alias)
	require.NoError(t, err)
	cryptotest.KeyProvider(t, p)
}

// TestKMSKeyMigration: DEKs wrapped under a previous CMK keep unwrapping when
// it is listed; a DEK can't be unwrapped by naming the wrong (accepted) key.
func TestKMSKeyMigration(t *testing.T) {
	t.Parallel()
	c := localKMS(t)
	ctx := context.Background()
	oldARN, oldAlias := newKey(t, c)
	newARN, _ := newKey(t, c)

	before, err := kms.New(ctx, c, oldAlias)
	require.NoError(t, err)
	ec := crypto.TenantContext(uuid.NewString())
	dk, err := before.GenerateDataKey(ctx, ec)
	require.NoError(t, err)
	assert.Equal(t, oldARN, dk.KeyID)

	after, err := kms.New(ctx, c, newARN, oldARN)
	require.NoError(t, err)
	got, err := after.Unwrap(ctx, dk.Wrapped, dk.KeyID, ec)
	require.NoError(t, err)
	assert.Equal(t, dk.Plaintext, got)

	_, err = after.Unwrap(ctx, dk.Wrapped, newARN, ec)
	assert.ErrorIs(t, err, crypto.ErrDecrypt, "steering a ciphertext to another key fails")

	withoutOld, err := kms.New(ctx, c, newARN)
	require.NoError(t, err)
	_, err = withoutOld.Unwrap(ctx, dk.Wrapped, dk.KeyID, ec)
	assert.ErrorIs(t, err, crypto.ErrUnknownKey, "an unlisted previous key is refused")
}

// TestKMSDisabledKeyIsOperational: a disabled CMK refuses at startup, and a
// key disabled at runtime surfaces as an operational error, not ErrDecrypt.
func TestKMSDisabledKeyIsOperational(t *testing.T) {
	t.Parallel()
	c := localKMS(t)
	ctx := context.Background()
	arn, _ := newKey(t, c)
	p, err := kms.New(ctx, c, arn)
	require.NoError(t, err)
	ec := crypto.TenantContext(uuid.NewString())
	dk, err := p.GenerateDataKey(ctx, ec)
	require.NoError(t, err)

	_, err = c.DisableKey(ctx, &awskms.DisableKeyInput{KeyId: aws.String(arn)})
	require.NoError(t, err)
	_, err = p.Unwrap(ctx, dk.Wrapped, dk.KeyID, ec)
	require.Error(t, err)
	assert.NotErrorIs(t, err, crypto.ErrDecrypt)

	_, err = kms.New(ctx, c, arn)
	assert.Error(t, err, "a disabled key refuses at startup")
}
