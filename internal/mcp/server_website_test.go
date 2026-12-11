package mcp

import (
	"strings"
	"testing"
)

// The MCP server advertises its homepage to clients in two places: the
// initialize handshake (server info) and the HTTP discovery document. Both
// must name the current homepage. relicta.tech expires on 2026-12-15
// (relicta-tech/relicta#427) and can be registered by anyone, so a client
// following the advertised link must never land there.
func TestServerAdvertisesCurrentWebsite(t *testing.T) {
	const want = "https://relicta.klarlabs.de"

	s, err := NewServer("1.0.0")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	tests := []struct {
		name string
		got  string
	}{
		{name: "initialize server info", got: s.server.Info().WebsiteURL},
		{name: "HTTP discovery document", got: s.discovery().Server.WebsiteURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != want {
				t.Errorf("WebsiteURL = %q, want %q", tt.got, want)
			}
			if strings.Contains(tt.got, "relicta.tech") {
				t.Errorf("WebsiteURL %q points at the retired relicta.tech domain", tt.got)
			}
		})
	}
}
