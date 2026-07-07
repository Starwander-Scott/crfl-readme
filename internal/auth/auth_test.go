package auth

import (
	"testing"
)

func TestChallengeResponse(t *testing.T) {
	a := NewAuthenticator("secret123")
	challenge, err := a.GenerateChallenge()
	if err != nil {
		t.Fatalf("GenerateChallenge: %v", err)
	}
	if len(challenge) != ChallengeSize {
		t.Errorf("challenge size: got %d, want %d", len(challenge), ChallengeSize)
	}

	response := a.Respond(challenge)
	if len(response) != 32 {
		t.Errorf("response size: got %d, want 32", len(response))
	}

	if !a.Verify(challenge, response) {
		t.Error("verification failed for correct response")
	}
}

func TestVerifyWrongPassword(t *testing.T) {
	a := NewAuthenticator("secret")
	b := NewAuthenticator("different")

	challenge, _ := a.GenerateChallenge()
	wrongResponse := b.Respond(challenge)

	if a.Verify(challenge, wrongResponse) {
		t.Error("verification should fail for wrong password")
	}
}

func TestVerifyWrongChallenge(t *testing.T) {
	a := NewAuthenticator("secret")

	challenge1, _ := a.GenerateChallenge()
	challenge2, _ := a.GenerateChallenge()
	response := a.Respond(challenge2)

	if a.Verify(challenge1, response) {
		t.Error("verification should fail for wrong challenge")
	}
}

func TestChallengeUniqueness(t *testing.T) {
	a := NewAuthenticator("secret")
	c1, _ := a.GenerateChallenge()
	c2, _ := a.GenerateChallenge()

	same := true
	for i := range c1 {
		if c1[i] != c2[i] {
			same = false
			break
		}
	}
	if same {
		t.Error("two challenges should not be identical")
	}
}

func TestResponseDeterministic(t *testing.T) {
	a := NewAuthenticator("secret")
	challenge := make([]byte, ChallengeSize)
	for i := range challenge {
		challenge[i] = byte(i)
	}

	r1 := a.Respond(challenge)
	r2 := a.Respond(challenge)

	if len(r1) != len(r2) {
		t.Fatal("response lengths differ")
	}
	for i := range r1 {
		if r1[i] != r2[i] {
			t.Fatal("responses for same challenge+password should be identical")
		}
	}
}
