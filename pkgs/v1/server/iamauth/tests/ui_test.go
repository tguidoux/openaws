package tests

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestUIAuthenticatorRequiresFullServiceAccess(t *testing.T) {
	roots := credentials.NewMemoryCredentialStore()
	root, err := roots.Create("root", "us-east-1", account)
	require.NoError(t, err)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: account, RootCredentials: roots})
	userKey := func(name string, policies ...string) *iam.AccessKey {
		_, err := engine.CreateUser(iam.CreateUserInput{UserName: name})
		require.NoError(t, err)
		for _, p := range policies {
			require.NoError(t, engine.AttachPolicy(iam.KindUser, name, "arn:aws:iam::aws:policy/"+p))
		}
		k, err := engine.CreateAccessKey(name)
		require.NoError(t, err)
		return k
	}
	admin := userKey("admin", "AdministratorAccess")
	sqsAdmin := userKey("sqs-admin", "AmazonSQSFullAccess")
	reader := userKey("reader", "ReadOnlyAccess")
	denied := userKey("denied", "AdministratorAccess")
	require.NoError(t, engine.PutInlinePolicy(iam.KindUser, "denied", "no-purge",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"sqs:PurgeQueue","Resource":"*"}]}`))

	auth := iamauth.UIAuthenticator(iamauth.Local{Resolver: engine}, account, "sqs")
	login := func(id, secret string) (ui.Principal, error) {
		return auth(context.Background(), httptest.NewRequest("POST", "/login", nil), id, secret)
	}

	p, err := login(root.AccessKeyID, root.SecretAccessKey)
	require.NoError(t, err)
	assert.True(t, p.Root)

	p, err = login(admin.AccessKeyID, admin.SecretAccessKey)
	require.NoError(t, err)
	assert.False(t, p.Root, "IAM users never manage root access keys")
	assert.Equal(t, "arn:aws:iam::"+account+":user/admin", p.Name)

	_, err = login(sqsAdmin.AccessKeyID, sqsAdmin.SecretAccessKey)
	assert.NoError(t, err)

	_, err = login(reader.AccessKeyID, reader.SecretAccessKey)
	assert.ErrorContains(t, err, "sqs:*", "read-only principals cannot use the full-access UI")

	_, err = login(denied.AccessKeyID, denied.SecretAccessKey)
	assert.ErrorContains(t, err, "Deny", "a Deny on the service blocks the UI")

	_, err = login(admin.AccessKeyID, "wrong")
	assert.ErrorIs(t, err, ui.ErrInvalidLogin)
	_, err = login("AKIAUNKNOWN000000000", "x")
	assert.ErrorIs(t, err, ui.ErrInvalidLogin)
}
