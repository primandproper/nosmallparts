package main

import (
	"encoding/base64"
	"time"

	"github.com/primandproper/nosmallparts/backend/internal/config"

	signincfg "github.com/primandproper/platform-go/v15/authentication/signin/config"
	identitycfg "github.com/primandproper/platform-go/v15/identity/config"
	"github.com/primandproper/platform-go/v15/service"
	tokenscfg "github.com/primandproper/primitives-go/v3/authentication/tokens/config"
	primitivesconfig "github.com/primandproper/primitives-go/v3/config"
	"github.com/primandproper/primitives-go/v3/cookies"
	encryptioncfg "github.com/primandproper/primitives-go/v3/cryptography/encryption/config"
	databasecfg "github.com/primandproper/primitives-go/v3/database/config"
	"github.com/primandproper/primitives-go/v3/encoding"
	"github.com/primandproper/primitives-go/v3/observability"
	"github.com/primandproper/primitives-go/v3/observability/logging"
	loggingcfg "github.com/primandproper/primitives-go/v3/observability/logging/config"
	"github.com/primandproper/primitives-go/v3/routing/backends/stdlib"
	routingcfg "github.com/primandproper/primitives-go/v3/routing/config"
	grpcserver "github.com/primandproper/primitives-go/v3/server/grpc"
	httpserver "github.com/primandproper/primitives-go/v3/server/http"
)

// Each builder returns a fully-formed *config.Config for one environment. The
// configs are constructed here as real, typed Go objects (the compiler and the
// config's own ValidateWithContext are the guardrails) and then Render projects
// them to the JSON files under config/.
//
// A platform subsystem is composed into the process by being present here and
// by nothing else, so this file is also the shortest statement of what a
// nosmallparts process is made of: a SQLite database, the identity directory,
// sign-in over it, a token issuer, the cookie keys a browser's refresh token is
// sealed with, and an HTTP server that carries the gRPC server's services as
// gRPC-web.

const (
	// httpPort is the one port a browser reaches: the web app, gRPC-web and
	// the stage WebSocket. The native gRPC listener stays internal.
	httpPort = 3001
	grpcPort = 50051

	// grpcWebPrefix is where the gRPC services are reached over HTTP.
	grpcWebPrefix = "/grpc"

	tokenIssuer = "nosmallparts"

	// ownerRole is what a registrant holds in the account sign-in mints for
	// them. Nothing reads it; sign-in refuses to register without one.
	ownerRole = "owner"

	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 30 * 24 * time.Hour

	// invitationTTL is set only because an identity block holding nothing but
	// defaults is released as unconfigured. Nothing here invites anybody.
	invitationTTL = 7 * 24 * time.Hour
)

// The local keys are fixed so a local sign-in survives a restart. They sign and
// seal nothing outside a laptop.
const (
	localDevSigningKey = "nosmallparts-localdev-signing-00"
	localDevBlockKey   = "nosmallparts-localdev-blockkey00"
)

// The production markers decode cleanly at the right lengths so the rendered
// file validates; the environment replaces each at deploy.
const (
	productionSigningKeyMarker = "REPLACE_AT_DEPLOY_signing_key_00"
	productionBlockKeyMarker   = "REPLACE_AT_DEPLOY_block_key_0000"
)

// currentKeyID names the one key each keyset holds. Rotating means a second
// key and a new name here.
const currentKeyID = "k1"

func base64URLKey(raw string) string {
	return base64.URLEncoding.EncodeToString([]byte(raw))
}

func base64StdKey(raw string) string {
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

// cookieEncryption is the cipher the cookie key is used under, and its ID.
func cookieEncryption() encryptioncfg.Config {
	return encryptioncfg.Config{Provider: encryptioncfg.ProviderAES, CurrentKeyID: currentKeyID}
}

// platform is what both environments share: every subsystem present, the
// table prefixes left at their defaults because nosmallparts has the database
// to itself, and migrations run on boot because one machine owns the file.
func platform(level logging.Level, databasePath string, cookieConfig *cookies.Config) service.Config {
	return service.Config{
		Name: config.DefaultServiceName,
		Observability: observability.Config{
			Logging: loggingcfg.Config{
				Provider:    loggingcfg.ProviderSlog,
				ServiceName: config.DefaultServiceName,
				Level:       level,
			},
		},
		Database: &databasecfg.Config{
			Provider:        databasecfg.ProviderSQLite,
			ReadConnection:  databasecfg.ConnectionDetails{Database: databasePath},
			WriteConnection: databasecfg.ConnectionDetails{Database: databasePath},
			RunMigrations:   true,
		},
		Identity: &identitycfg.Config{InvitationTTL: primitivesconfig.Duration(invitationTTL)},
		SignIn: &signincfg.Config{
			DefaultOwnerRoles: []string{ownerRole},
			TokenTTL:          primitivesconfig.Duration(accessTokenTTL),
			RefreshTokens:     signincfg.RefreshTokensConfig{TTL: primitivesconfig.Duration(refreshTokenTTL)},
		},
		Tokens: &tokenscfg.Config{
			Provider:     tokenscfg.ProviderJWT,
			Issuer:       tokenIssuer,
			Audience:     tokenIssuer,
			CurrentKeyID: currentKeyID,
		},
		Cookies:  cookieConfig,
		Encoding: &encoding.Config{ContentType: "application/json"},
		Routing: &routingcfg.Config{
			Provider: routingcfg.ProviderStdlib,
			Stdlib:   &stdlib.Config{ServiceName: config.DefaultServiceName},
		},
		HTTPServer: &httpserver.Config{Port: httpPort},
		GRPCServer: &grpcserver.Config{Port: grpcPort},
		GRPCWeb:    &service.GRPCWebConfig{PathPrefix: grpcWebPrefix},
	}
}

// buildLocalDevConfig is the config a developer runs against locally: debug
// logging, a database under ./data, and cookies a plain-HTTP localhost accepts.
func buildLocalDevConfig() *config.Config {
	return &config.Config{
		Config: platform(
			logging.DebugLevel,
			"data/nosmallparts.db",
			&cookies.Config{Lifetime: primitivesconfig.Duration(refreshTokenTTL)},
		),
		Keys: config.KeysConfig{
			TokenSigningKey:  primitivesconfig.Secret(base64URLKey(localDevSigningKey)),
			CookieBlockKey:   primitivesconfig.Secret(base64StdKey(localDevBlockKey)),
			CookieEncryption: cookieEncryption(),
		},
	}
}

// buildProductionConfig is the config for the Fly deployment: info logging,
// the database on the /data volume, and secure cookies keyed from the
// environment.
func buildProductionConfig() *config.Config {
	return &config.Config{
		Config: platform(
			logging.InfoLevel,
			"/data/nosmallparts.db",
			&cookies.Config{Lifetime: primitivesconfig.Duration(refreshTokenTTL), SecureOnly: true},
		),
		Keys: config.KeysConfig{
			TokenSigningKey:  primitivesconfig.Secret(base64URLKey(productionSigningKeyMarker)),
			CookieBlockKey:   primitivesconfig.Secret(base64StdKey(productionBlockKeyMarker)),
			CookieEncryption: cookieEncryption(),
		},
	}
}
