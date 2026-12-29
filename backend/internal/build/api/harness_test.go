package api_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/primandproper/nosmallparts/backend/internal/build/api"
	"github.com/primandproper/nosmallparts/backend/internal/config"
	"github.com/primandproper/nosmallparts/backend/internal/livekit"
	"github.com/primandproper/nosmallparts/backend/internal/proto/livekitpb"
	"github.com/primandproper/nosmallparts/backend/internal/proto/scriptspb"
	"github.com/primandproper/nosmallparts/backend/internal/proto/stagepb"

	signincfg "github.com/primandproper/platform-go/v16/authentication/signin/config"
	"github.com/primandproper/platform-go/v16/authentication/signin/signinpb"
	identitycfg "github.com/primandproper/platform-go/v16/identity/config"
	"github.com/primandproper/platform-go/v16/identity/identitypb"
	"github.com/primandproper/platform-go/v16/service"
	tokenscfg "github.com/primandproper/primitives-go/v3/authentication/tokens/config"
	primitivesconfig "github.com/primandproper/primitives-go/v3/config"
	"github.com/primandproper/primitives-go/v3/cookies"
	cookiescfg "github.com/primandproper/primitives-go/v3/cookies/config"
	encryptioncfg "github.com/primandproper/primitives-go/v3/cryptography/encryption/config"
	databasecfg "github.com/primandproper/primitives-go/v3/database/config"
	"github.com/primandproper/primitives-go/v3/encoding"
	"github.com/primandproper/primitives-go/v3/observability"
	loggingcfg "github.com/primandproper/primitives-go/v3/observability/logging/config"
	"github.com/primandproper/primitives-go/v3/pointer"
	"github.com/primandproper/primitives-go/v3/routing/backends/stdlib"
	routingcfg "github.com/primandproper/primitives-go/v3/routing/config"
	grpcserver "github.com/primandproper/primitives-go/v3/server/grpc"
	httpserver "github.com/primandproper/primitives-go/v3/server/http"

	"github.com/samber/do/v2"
	"github.com/shoenig/test/must"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

// testAdminEmails is what the TypeScript suite's setup put in ADMIN_EMAILS,
// mixed case included, so the case-insensitive match is exercised end to end.
var testAdminEmails = []string{"admin@example.com", "Boss@Example.COM"}

// testPassword is long enough for the password policy.
const testPassword = "password-123"

// harness is one running server over a fresh database: the gRPC services on
// one loopback port and the HTTP routes on another.
type harness struct {
	injector do.Injector
	video    *fakeVideo
	signIn   signinpb.SignInServiceClient
	scripts  scriptspb.PlayScriptsServiceClient
	stages   stagepb.StagesServiceClient
	livekit  livekitpb.LiveKitServiceClient
	http     *http.Client
	httpURL  string
	users    atomic.Int64
}

// testConfig is a whole serving config over a database in dir, with every
// listener on an ephemeral port and every sweeper off.
func testConfig(dir string) *config.Config {
	path := filepath.Join(dir, "test.db")

	return &config.Config{
		Name: config.DefaultServiceName,
		Observability: observability.Config{
			// Logging is left unconfigured, which is a noop: a parallel suite
			// writing every request's log line is noise nobody reads.
			Logging: loggingcfg.Config{},
		},
		Database: &databasecfg.Config{
			Provider:        databasecfg.ProviderSQLite,
			ReadConnection:  databasecfg.ConnectionDetails{Database: path},
			WriteConnection: databasecfg.ConnectionDetails{Database: path},
			RunMigrations:   true,
			MaxPingAttempts: 1,
		},
		Identity: &identitycfg.Config{InvitationTTL: primitivesconfig.Duration(time.Hour)},
		SignIn: &signincfg.Config{
			DefaultOwnerRoles: []string{"owner"},
			RefreshTokens:     signincfg.RefreshTokensConfig{SweepInterval: pointer.To(primitivesconfig.Duration(0))},
		},
		Tokens: &tokenscfg.Config{
			Provider:     tokenscfg.ProviderJWT,
			Issuer:       "nosmallparts-test",
			Audience:     "nosmallparts-test",
			CurrentKeyID: "k1",
		},
		Cookies: &cookies.Config{
			Lifetime: primitivesconfig.Duration(time.Hour),
		},
		Keys: config.KeysConfig{
			Tokens: tokenscfg.KeysConfig{Keys: map[string]primitivesconfig.Secret{
				"k1": primitivesconfig.Secret(base64.StdEncoding.EncodeToString([]byte("nosmallparts-test-signing-key-00"))),
			}},
			Cookies: cookiescfg.EncryptorConfig{
				Config: encryptioncfg.Config{Provider: encryptioncfg.ProviderAES, CurrentKeyID: "k1"},
				KeysConfig: encryptioncfg.KeysConfig{Keys: map[string]primitivesconfig.Secret{
					"k1": primitivesconfig.Secret(base64.StdEncoding.EncodeToString([]byte("nosmallparts-test-block-key-0000"))),
				}},
			},
		},
		Encoding: &encoding.Config{ContentType: "application/json"},
		Routing: &routingcfg.Config{
			Provider: routingcfg.ProviderStdlib,
			Stdlib:   &stdlib.Config{ServiceName: config.DefaultServiceName, SilenceRouteLogging: true},
		},
		// Port 0 is an ephemeral port, but a block holding nothing beyond its
		// defaults is released as unconfigured, so each names one setting.
		HTTPServer:  &httpserver.Config{StartupDeadline: primitivesconfig.Duration(10 * time.Second)},
		GRPCServer:  &grpcserver.Config{MaxReceiveMessageSize: grpcserver.DefaultMaxMessageSize},
		GRPCWeb:     &service.GRPCWebConfig{PathPrefix: "/grpc"},
		AdminEmails: testAdminEmails,
		// The TypeScript suite's shortened timers, so the timed cases run fast.
		// The host grace, the cleanup delay and the vacancy claim window are
		// longer than its 80ms, 100ms and 150ms: a real socket reconnecting or
		// claiming under the race detector can take longer than that, where the
		// old suite's fake one was instant, and those cases are about acting
		// inside the window.
		Stages: config.StagesConfig{
			HostGrace:      500 * time.Millisecond,
			VacancyClaim:   600 * time.Millisecond,
			CleanupDelay:   500 * time.Millisecond,
			IdleAfter:      5 * time.Minute,
			ReaperInterval: time.Minute,
			Countdown:      40 * time.Millisecond,
		},
	}
}

// newHarness starts a server and stops it when the test ends. Each edit
// changes the config before the server is built from it.
func newHarness(t *testing.T, edits ...func(*config.Config)) *harness {
	t.Helper()

	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))

	cfg := testConfig(t.TempDir())
	for _, edit := range edits {
		edit(cfg)
	}

	must.NoError(t, cfg.ValidateWithContext(ctx))

	i, err := api.BuildInjector(ctx, cfg)
	must.NoError(t, err)

	video := &fakeVideo{}
	do.OverrideValue[livekit.Admin](i, video)

	svc, err := api.New(i)
	must.NoError(t, err)

	done := make(chan error, 1)

	go func() { done <- svc.Run(ctx) }()

	t.Cleanup(func() {
		cancel()

		select {
		case runErr := <-done:
			must.NoError(t, runErr)
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop within 10s")
		}
	})

	grpcAddr, err := do.MustInvoke[*grpcserver.Server](i).Addr(ctx)
	must.NoError(t, err)

	httpAddr, err := do.MustInvoke[*httpserver.APIServer](i).Addr(ctx)
	must.NoError(t, err)

	conn, err := grpc.NewClient(grpcAddr.String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	must.NoError(t, err)

	t.Cleanup(func() { must.NoError(t, conn.Close()) })

	return &harness{
		injector: i,
		video:    video,
		signIn:   signinpb.NewSignInServiceClient(conn),
		scripts:  scriptspb.NewPlayScriptsServiceClient(conn),
		stages:   stagepb.NewStagesServiceClient(conn),
		livekit:  livekitpb.NewLiveKitServiceClient(conn),
		http:     &http.Client{Timeout: 10 * time.Second},
		httpURL:  "http://" + httpAddr.String(),
	}
}

// testUser is somebody registered and signed in.
type testUser struct {
	ID           string
	Email        string
	Password     string
	Token        string
	RefreshToken string
}

// signUpUser registers a user the way the web app will: the email is the
// username and the name is the first name. Then it signs them in.
func (h *harness) signUpUser(t *testing.T, email string) *testUser {
	t.Helper()

	n := h.users.Add(1)
	if email == "" {
		email = fmt.Sprintf("user%d@test.example", n)
	}

	registered, err := h.signIn.Register(t.Context(), registerRequest(email, testPassword, fmt.Sprintf("User %d", n)))
	must.NoError(t, err)

	user := &testUser{ID: registered.GetRegistration().GetUser().GetId(), Email: email, Password: testPassword}

	issued, err := h.signIn.LoginForToken(t.Context(), &signinpb.LoginForTokenRequest{
		Credentials: &signinpb.Credentials{EmailAddress: email, Password: testPassword},
	})
	must.NoError(t, err)

	user.Token = issued.GetToken().GetToken()
	user.RefreshToken = issued.GetToken().GetRefreshToken()

	return user
}

func registerRequest(email, password, name string) *signinpb.RegisterRequest {
	return &signinpb.RegisterRequest{
		User: &identitypb.UserRegistrationInput{
			Username:     email,
			EmailAddress: email,
			FirstName:    name,
		},
		Account:    &identitypb.AccountCreationInput{Name: name},
		Credential: &signinpb.RegisterRequest_Password{Password: password},
	}
}

// as is a context carrying a user's access token, or none for nil.
func as(ctx context.Context, user *testUser) context.Context {
	if user == nil {
		return ctx
	}

	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+user.Token)
}

// sampleScript is the TypeScript suite's SAMPLE_SCRIPT_INPUT.
func sampleScript() *scriptspb.PlayInput {
	return &scriptspb.PlayInput{
		Title:       "Two Hander",
		Description: "A short scene",
		Author:      pointer.To("Test Author"),
		IsPublic:    true,
		Cast: []*scriptspb.CastMember{
			{Id: "a", Name: "Alice"},
			{Id: "b", Name: "Bob"},
		},
		Lines: []*scriptspb.PlayLine{
			{CastMemberIds: []string{"a"}, Text: "Line one", Index: 0},
			{CastMemberIds: []string{"b"}, Text: "Line two", Index: 1},
			{CastMemberIds: []string{"a"}, Text: "Line three", Index: 2},
		},
	}
}

// createScript creates a script as a user, with the sample's fields changed by
// edit, and answers what came back.
func (h *harness) createScript(t *testing.T, user *testUser, edit func(*scriptspb.PlayInput)) *scriptspb.Play {
	t.Helper()

	input := sampleScript()
	if edit != nil {
		edit(input)
	}

	res, err := h.scripts.CreatePlayScript(as(t.Context(), user), &scriptspb.CreatePlayScriptRequest{Play: input})
	must.NoError(t, err)

	return res.GetPlay()
}

// fakeVideo is livekit.Admin recording what a host's kick and mute asked of
// the video room.
type fakeVideo struct {
	muted   map[string]bool
	removed []string
	mu      sync.Mutex
}

var _ livekit.Admin = (*fakeVideo)(nil)

func (f *fakeVideo) RemoveParticipant(_ context.Context, room, identity string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.removed = append(f.removed, room+"/"+identity)
}

func (f *fakeVideo) SetMuted(_ context.Context, room, identity string, muted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.muted == nil {
		f.muted = map[string]bool{}
	}

	f.muted[room+"/"+identity] = muted
}

func (f *fakeVideo) wasRemoved(room, identity string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Contains(f.removed, room+"/"+identity)
}

func (f *fakeVideo) mutedState(room, identity string) (muted, set bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	muted, set = f.muted[room+"/"+identity]

	return muted, set
}
