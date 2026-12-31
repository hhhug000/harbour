// Package crypto encrypts credentials at rest with AES-256-GCM.
//
// Layout: version (1) | key ID (4) | nonce (12) | ciphertext and tag.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

const (
	version  = 1
	keyIDLen = 4
	nonceLen = 12
	header   = 1 + keyIDLen
)

var ErrDecrypt = errors.New("crypto: cannot decrypt value")

type key struct {
	id   []byte
	aead cipher.AEAD
}

// Sealer encrypts with the current key and decrypts with any known key.
type Sealer struct{ keys []key }

// NewSealer takes the current 32-byte key and, during rotation, older ones.
func NewSealer(current []byte, previous ...[]byte) (*Sealer, error) {
	s := &Sealer{}
	for _, raw := range append([][]byte{current}, previous...) {
		if len(raw) != 32 {
			return nil, errors.New("crypto: master key must be 32 bytes")
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(append([]byte("harbour-key-id:"), raw...))
		s.keys = append(s.keys, key{id: sum[:keyIDLen], aead: aead})
	}
	return s, nil
}

func additionalData(head []byte, context string) []byte {
	return append(bytes.Clone(head), context...)
}

// Seal binds the value to context (such as "apps.env_enc:<id>"), so a
// ciphertext copied to another row or column does not decrypt.
func (s *Sealer) Seal(plaintext []byte, context string) []byte {
	k := s.keys[0]
	out := make([]byte, 0, header+nonceLen+len(plaintext)+k.aead.Overhead())
	out = append(out, version)
	out = append(out, k.id...)
	nonce := make([]byte, nonceLen)
	rand.Read(nonce) // never returns an error since Go 1.24
	aad := additionalData(out, context)
	out = append(out, nonce...)
	return k.aead.Seal(out, nonce, plaintext, aad)
}

func (s *Sealer) Open(sealed []byte, context string) ([]byte, error) {
	if len(sealed) < header+nonceLen || sealed[0] != version {
		return nil, ErrDecrypt
	}
	for _, k := range s.keys {
		if !bytes.Equal(k.id, sealed[1:header]) {
			continue
		}
		body := sealed[header:]
		plain, err := k.aead.Open(nil, body[:nonceLen], body[nonceLen:], additionalData(sealed[:header], context))
		if err != nil {
			return nil, ErrDecrypt
		}
		return plain, nil
	}
	return nil, ErrDecrypt
}

// NeedsReseal reports whether a value was written with an older key.
func (s *Sealer) NeedsReseal(sealed []byte) bool {
	return len(sealed) < header || !bytes.Equal(s.keys[0].id, sealed[1:header])
}
