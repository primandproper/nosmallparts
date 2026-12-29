package config

import (
	tokenscfg "github.com/primandproper/primitives-go/v3/authentication/tokens/config"
	cookiescfg "github.com/primandproper/primitives-go/v3/cookies/config"
)

// KeysConfig is the key material a serving process needs, each key in base64
// under an ID. The platform's tokens block names which signing key is current
// and holds none, and the cookie ring is configured whole.
//
// Rotating means adding the new key everywhere first, then changing the current
// ID.
type KeysConfig struct {
	_ struct{} `json:"-"`

	Tokens  tokenscfg.KeysConfig       `envPrefix:"TOKENS_"             json:"tokens"`
	Cookies cookiescfg.EncryptorConfig `envPrefix:"COOKIES_ENCRYPTION_" json:"cookies"`
}
