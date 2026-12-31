package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

// sealer encrypts upstream credentials, and the arguments of calls awaiting
// approval, at rest. What a value belongs to is bound in as associated data, so
// a ciphertext copied onto another row does not decrypt.
type sealer struct{ aead cipher.AEAD }

func newSealer(hexKey string) (*sealer, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("secret key must be 64 hex characters (openssl rand -hex 32)")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead}, nil
}

func (s *sealer) seal(owner, plain string) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce) // never fails: crypto/rand aborts the program instead
	return s.aead.Seal(nonce, nonce, []byte(plain), []byte(owner))
}

func (s *sealer) open(owner string, sealed []byte) (string, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("stored credential is corrupt")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(owner))
	if err != nil {
		return "", errors.New("cannot decrypt stored credential: has MCPHUB_SECRET_KEY changed?")
	}
	return string(plain), nil
}

// newAPIKey returns a random agent key and the hash to store. The key has 256
// bits of entropy, so a plain fast hash is enough.
func newAPIKey() (key string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	key = "mcph_" + base64.RawURLEncoding.EncodeToString(b)
	return key, hashKey(key)
}

func hashKey(key string) []byte {
	h := sha256.Sum256([]byte(key))
	return h[:]
}
