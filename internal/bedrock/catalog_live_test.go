package bedrock

import (
	"os"
	"testing"
)

// TestCatalogLive reads the real account's offers when GARTH_LIVE_AWS=1.
func TestCatalogLive(t *testing.T) {
	if os.Getenv("GARTH_LIVE_AWS") != "1" {
		t.Skip("GARTH_LIVE_AWS not set")
	}
	c, err := NewCatalog(t.Context(), "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	offers, err := c.Offers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range offers {
		t.Logf("%-50s %-28s %-14s known=%v $%v/$%v", o.ID, o.Label, o.Access, o.Known, o.Price.Input, o.Price.Output)
	}
}
