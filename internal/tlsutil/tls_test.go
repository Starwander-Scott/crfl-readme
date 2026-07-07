package tlsutil

import (
	"testing"
)

func TestParseCertSpec(t *testing.T) {
	tests := []struct {
		input    string
		pairsLen int
		hasError bool
	}{
		{"cert.pem:key.pem", 1, false},
		{"a.pem:b.pem,c.pem:d.pem", 2, false},
		{"a.pem:b.pem,c.pem:d.pem,e.pem:f.pem", 3, false},
		// "a:b:c" is valid: cert="a", key="b:c" (useful for Windows paths).
		{"a:b:c", 1, false},
		{"no-colon", 0, true},
		{":", 0, true},
		{"", 0, true},
	}

	for _, tt := range tests {
		pairs, err := ParseCertSpec(tt.input)
		if tt.hasError && err == nil {
			t.Errorf("ParseCertSpec(%q): expected error", tt.input)
			continue
		}
		if !tt.hasError && err != nil {
			t.Errorf("ParseCertSpec(%q): unexpected error: %v", tt.input, err)
			continue
		}
		if len(pairs) != tt.pairsLen {
			t.Errorf("ParseCertSpec(%q): got %d pairs, want %d", tt.input, len(pairs), tt.pairsLen)
		}
	}
}

func TestParseCertSpecTrimsSpaces(t *testing.T) {
	pairs, err := ParseCertSpec(" a.pem : b.pem , c.pem : d.pem ")
	if err != nil {
		t.Fatalf("ParseCertSpec: %v", err)
	}
	if len(pairs) != 2 {
		t.Fatalf("got %d pairs, want 2", len(pairs))
	}
	if pairs[0].CertFile != "a.pem" || pairs[0].KeyFile != "b.pem" {
		t.Errorf("pair 0: %+v", pairs[0])
	}
	if pairs[1].CertFile != "c.pem" || pairs[1].KeyFile != "d.pem" {
		t.Errorf("pair 1: %+v", pairs[1])
	}
}

func TestServerConfigNoCerts(t *testing.T) {
	cfg, err := ServerConfig(nil)
	if err != nil {
		t.Fatalf("ServerConfig: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected a config")
	}
	if len(cfg.Certificates) != 0 {
		t.Errorf("expected 0 certs, got %d", len(cfg.Certificates))
	}
}

func TestClientConfig(t *testing.T) {
	cfg := ClientConfig()
	if cfg == nil {
		t.Fatal("expected a config")
	}
	if cfg.MinVersion == 0 {
		t.Error("expected TLS version to be set")
	}
}
