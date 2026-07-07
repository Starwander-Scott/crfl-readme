package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
)

const ChallengeSize = 32

type Authenticator struct {
	password []byte
}

func NewAuthenticator(password string) *Authenticator {
	return &Authenticator{password: []byte(password)}
}

// GenerateChallenge produces a random 32-byte challenge.
func (a *Authenticator) GenerateChallenge() ([]byte, error) {
	challenge := make([]byte, ChallengeSize)
	if _, err := rand.Read(challenge); err != nil {
		return nil, err
	}
	return challenge, nil
}

// Respond computes HMAC-SHA256(challenge, password).
func (a *Authenticator) Respond(challenge []byte) []byte {
	mac := hmac.New(sha256.New, a.password)
	mac.Write(challenge)
	return mac.Sum(nil)
}

// Verify checks whether the response matches the expected HMAC.
func (a *Authenticator) Verify(challenge, response []byte) bool {
	expected := a.Respond(challenge)
	return hmac.Equal(expected, response)
}
