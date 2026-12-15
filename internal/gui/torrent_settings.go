//go:build !(android || ios)

package gui

import (
	"fmt"
	"net"
	"slices"

	"github.com/alexballas/refyne/v2"
	"github.com/alexballas/refyne/v2/lang"
	"github.com/alexballas/refyne/v2/widget"
)

func newTorrentInterfaceSelect(prefs fyne.Preferences, listInterfaces func() ([]net.Interface, error)) (*widget.Select, func()) {
	picker := widget.NewSelect(nil, nil)
	systemDefault := lang.L("System Default")
	refresh := func() {
		interfaces, _ := listInterfaces()
		var names []string
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
				names = append(names, iface.Name)
			}
		}
		slices.Sort(names)
		options := append([]string{systemDefault}, names...)
		saved := prefs.String(torrentInterfacePref)
		selected := systemDefault
		unavailable := ""
		if saved != "" {
			selected = saved
			if !slices.Contains(names, saved) {
				unavailable = fmt.Sprintf(lang.L("%s (unavailable)"), saved)
				selected = unavailable
				options = append(options, unavailable)
			}
		}
		picker.OnChanged = nil
		picker.SetOptions(options)
		picker.SetSelected(selected)
		picker.OnChanged = func(choice string) {
			switch choice {
			case systemDefault:
				prefs.RemoveValue(torrentInterfacePref)
			case unavailable:
				prefs.SetString(torrentInterfacePref, saved)
			default:
				prefs.SetString(torrentInterfacePref, choice)
			}
		}
	}
	refresh()
	return picker, refresh
}
