package desktop

import (
	"strings"
	"testing"
)

func TestNetworkIDHidesTheGateway(t *testing.T) {
	id := NetworkID()
	if id != "default" && (!strings.HasPrefix(id, "gw:") || len(id) != 11) {
		t.Fatalf("id %q", id)
	}
	if id == NetworkID() { // stable between calls
		return
	}
	t.Fatal("not stable")
}
