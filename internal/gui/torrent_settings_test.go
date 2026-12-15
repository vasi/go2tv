//go:build !(android || ios)

package gui

import (
	"fmt"
	"net"
	"testing"

	"github.com/alexballas/refyne/v2/lang"
	"github.com/alexballas/refyne/v2/test"
)

func TestTorrentInterfaceSelectionSurvivesDisconnect(t *testing.T) {
	app := test.NewApp()
	t.Cleanup(app.Quit)
	prefs := app.Preferences()
	wifi := net.Interface{Name: "wlan0", Flags: net.FlagUp}
	vpn := net.Interface{Name: "wg0", Flags: net.FlagUp}
	interfaces := []net.Interface{wifi, vpn}
	picker, refresh := newTorrentInterfaceSelect(prefs, func() ([]net.Interface, error) {
		return interfaces, nil
	})

	picker.SetSelected(vpn.Name)
	if got := prefs.String(torrentInterfacePref); got != vpn.Name {
		t.Fatalf("saved interface = %q, want %q", got, vpn.Name)
	}
	interfaces = []net.Interface{wifi}
	refresh()
	if want := fmt.Sprintf(lang.L("%s (unavailable)"), vpn.Name); picker.Selected != want {
		t.Fatalf("selection after disconnect = %q, want %q", picker.Selected, want)
	}
	if got := prefs.String(torrentInterfacePref); got != vpn.Name {
		t.Fatalf("disconnect changed saved interface to %q", got)
	}
	interfaces = []net.Interface{wifi, vpn}
	refresh()
	if picker.Selected != vpn.Name {
		t.Fatalf("selection after reconnect = %q, want %q", picker.Selected, vpn.Name)
	}
	picker.SetSelected(lang.L("System Default"))
	if got := prefs.String(torrentInterfacePref); got != "" {
		t.Fatalf("system default left a saved interface of %q", got)
	}
}
