package config

import (
	"encoding/base64"

	"github.com/primandproper/primitives-go/v3/authentication/tokens"
	primitivesconfig "github.com/primandproper/primitives-go/v3/config"
	"github.com/primandproper/primitives-go/v3/cryptography/encryption"
	platformerrors "github.com/primandproper/primitives-go/v3/errors"
)

// KeysConfig is the key material a serving process needs. The platform's own
// blocks name which key is current and never hold one, so the keys are read
// here and handed to the injector as keysets.
//
// Each is base64: the signing key in the URL alphabet, the cookie key in the
// standard one. Both decode to 32 bytes.
type KeysConfig struct {
	_ struct{} `json:"-"`

	TokenSigningKey primitivesconfig.Secret `env:"TOKENS_SIGNING_KEY" json:"tokenSigningKey,omitzero"`
	CookieBlockKey  primitivesconfig.Secret `env:"COOKIES_BLOCK_KEY"  json:"cookieBlockKey,omitzero"`
}

// TokenKeyset is the signing key under the ID the tokens block names as current.
func (c *Config) TokenKeyset() (tokens.Keyset, error) {
	key, err := decodeKey(base64.URLEncoding, c.Keys.TokenSigningKey)
	if err != nil {
		return nil, platformerrors.Wrap(err, "reading "+EnvVarPrefix+"TOKENS_SIGNING_KEY")
	}

	return tokens.Keyset{tokens.KeyID(c.Tokens.CurrentKeyID): key}, nil
}

// CookieKeyset is the cookie key under the ID the encryption block names as current.
func (c *Config) CookieKeyset() (encryption.Keyset, error) {
	key, err := decodeKey(base64.StdEncoding, c.Keys.CookieBlockKey)
	if err != nil {
		return nil, platformerrors.Wrap(err, "reading "+EnvVarPrefix+"COOKIES_BLOCK_KEY")
	}

	return encryption.Keyset{encryption.KeyID(c.Encryption.CurrentKeyID): key}, nil
}

func decodeKey(enc *base64.Encoding, secret primitivesconfig.Secret) ([]byte, error) {
	if secret.Reveal() == "" {
		return nil, platformerrors.Wrap(platformerrors.ErrEmptyInputParameter, "no key is set")
	}

	key, err := enc.DecodeString(secret.Reveal())
	if err != nil {
		// The decoder's error quotes only an offset, never the key.
		return nil, platformerrors.Wrap(err, "decoding the key")
	}

	return key, nil
}
