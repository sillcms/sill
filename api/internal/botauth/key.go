package botauth

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// DirectoryPath is the well-known path that publishes the CMS's public verification key.
	DirectoryPath = "/.well-known/http-message-signatures-directory"
	// DirectoryContentType is the media type for HTTP message signature key directories.
	DirectoryContentType = "application/http-message-signatures-directory+json"
)

// Key is an Ed25519 signing key. Its private seed is never serialized.
type Key struct {
	private ed25519.PrivateKey
	public  ed25519.PublicKey
	x       string
	kid     string
}

// ParseKey reads a base64-encoded 32-byte Ed25519 seed.
func ParseKey(encodedSeed string) (*Key, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encodedSeed))
	if err != nil {
		return nil, errors.New("CMS_SIGNING_KEY is not valid base64")
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("CMS_SIGNING_KEY must decode to a 32-byte Ed25519 seed")
	}
	private := ed25519.NewKeyFromSeed(seed)
	public := private.Public().(ed25519.PublicKey)
	x := base64.RawURLEncoding.EncodeToString(public)
	thumbprintInput := fmt.Sprintf(`{"crv":"Ed25519","kty":"OKP","x":"%s"}`, x)
	thumbprint := sha256.Sum256([]byte(thumbprintInput))
	return &Key{
		private: private,
		public:  append(ed25519.PublicKey(nil), public...),
		x:       x,
		kid:     base64.RawURLEncoding.EncodeToString(thumbprint[:]),
	}, nil
}

// Public returns a copy of the key's public half.
func (k *Key) Public() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), k.public...)
}

// KeyID returns the key's RFC 7638 JWK thumbprint.
func (k *Key) KeyID() string {
	return k.kid
}

type directoryJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
}

// DirectoryJSON returns the public key directory served at DirectoryPath.
func (k *Key) DirectoryJSON() ([]byte, error) {
	return json.Marshal(struct {
		Keys []directoryJWK `json:"keys"`
	}{
		Keys: []directoryJWK{{Kty: "OKP", Crv: "Ed25519", X: k.x, Kid: k.kid}},
	})
}
