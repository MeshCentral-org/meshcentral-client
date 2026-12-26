package main

import (
	"image/color"
	"slices"
	"testing"
)

func TestOSIconName(t *testing.T) {
	for desc, want := range map[string]string{
		"Microsoft Windows 11 Pro - 24H2/26100": "windows",
		"Ubuntu 24.04.1 LTS":                    "ubuntu",
		"macOS 15.3":                            "apple",
		"Android 14":                            "android",
		"Android 13 (Linux 5.10)":               "android",
		"iOS 18.1":                              "apple",
		"iPadOS 17.4":                           "apple",
		"iPhone":                                "apple",
		"Raspbian GNU/Linux 12 (bookworm)":      "raspberry-pi",
		"Linux with a BIOS":                     "linux",
		"":                                      "server",
	} {
		got := osIconName(desc, "")
		if got != want {
			t.Errorf("%q: %s, want %s", desc, got, want)
		}
		src, err := iconFiles.ReadFile("icons/" + got + ".svg")
		if err != nil {
			t.Errorf("%q: no icon %s", desc, got)
			continue
		}
		if img := rasterize(src, 16, color.NRGBA{A: 0xff}); img == nil || !slices.ContainsFunc(img.Pix, func(b byte) bool { return b != 0 }) {
			t.Errorf("icon %s draws nothing", got)
		}
	}
}

// An OS without an icon of its own gets that of its agent's.
func TestOSIconNameByAgent(t *testing.T) {
	for _, c := range []struct{ desc, base, want string }{
		{"NixOS 25.11", "Linux", "linux"},
		{"Pop!_OS 24.04", "Linux", "linux"},
		{"Ubuntu 24.04.1 LTS", "Linux", "ubuntu"},
		{"Hyper-V Server", "Windows", "windows"},
		{"Windows", "Windows", "windows"},
		{"macOS", "macOS", "apple"},
		{"iOS", "iOS", "apple"},
		{"Android", "Android", "android"},
		{"ChromeOS", "ChromeOS", "linux"},
		{"FreeBSD", "FreeBSD", "server"},
	} {
		if got := osIconName(c.desc, c.base); got != c.want {
			t.Errorf("%q on %q: %s, want %s", c.desc, c.base, got, c.want)
		}
	}
}
