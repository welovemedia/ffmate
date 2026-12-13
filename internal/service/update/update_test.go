package update

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

var svc = NewService("0.0.0")

func TestCheckForUpdate(t *testing.T) {
	v, ok, err := svc.CheckForUpdate(false, true, false)

	assert.Nil(t, err, "Error")
	assert.True(t, ok, "Ok")
	assert.NotEqual(t, "0.0.0", v, "Version")
}

func TestPackageManagerFor(t *testing.T) {
	cases := map[string]string{
		"/opt/homebrew/Cellar/ffmate/2.0.0/bin/ffmate":        "homebrew",
		"/usr/local/Cellar/ffmate/2.0.0/bin/ffmate":           "homebrew",
		"/home/linuxbrew/.linuxbrew/Cellar/ffmate/bin/ffmate": "homebrew",
		"/nix/store/abc-ffmate-2.0.0/bin/ffmate":              "nix",
		"/snap/ffmate/12/bin/ffmate":                          "snap",
		"/usr/bin/ffmate":                                     "deb/rpm",
		"/usr/local/bin/ffmate":                               "",
		"/home/user/bin/ffmate":                               "",
		"C:\\Program Files\\ffmate\\ffmate.exe":               "",
	}
	for path, want := range cases {
		assert.Equal(t, want, packageManagerFor(path), path)
	}
}
