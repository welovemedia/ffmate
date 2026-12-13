package update

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sanbornm/go-selfupdate/selfupdate"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/service"
)

var updater = &selfupdate.Updater{
	ApiURL:     "https://earth.ffmate.io/_update/",
	BinURL:     "https://earth.ffmate.io/_update/",
	ForceCheck: true,
	CmdName:    "ffmate",
}

type Service struct {
	version string
}

func NewService(version string) *Service {
	// set here rather than at package init, where app.version is not yet populated
	updater.CurrentVersion = version
	return &Service{
		version: version,
	}
}

func (s *Service) CheckForUpdate(force bool, dry bool, dev bool) (string, bool, error) {
	res, found, err := s.UpdateAvailable(dev)
	if err != nil {
		return "", false, fmt.Errorf("failed to contact update server: %+v", err)
	}

	if !found {
		return "no newer version found", false, nil
	}

	if dry && !force {
		return fmt.Sprintf("found newer version: %s\n", res), true, nil
	}

	if pm := installedByPackageManager(); pm != "" {
		return fmt.Sprintf("found newer version: %s\n%s installation detected - please use your package manager to update ffmate", res, pm), true, nil
	}

	if !dry || force {
		err = updater.Update()
		if err != nil {
			return "", true, fmt.Errorf("failed to update to version: %+v", err)
		} else {
			return fmt.Sprintf("updated to version: %s\n", res), true, nil
		}
	}
	return "no updates found", false, nil
}

func (s *Service) UpdateAvailable(dev bool) (string, bool, error) {
	if dev {
		updater.ApiURL = "https://earth.ffmate.io/_update-dev/"
		updater.BinURL = "https://earth.ffmate.io/_update-dev/"
	} else {
		updater.ApiURL = "https://earth.ffmate.io/_update/"
		updater.BinURL = "https://earth.ffmate.io/_update/"
	}
	res, err := updater.UpdateAvailable()
	if err != nil {
		return "", false, err
	}
	if res == "" || res == s.version {
		return "", false, nil
	}

	return res, true, nil
}

// packageManagerPrefixes maps install locations to the package manager owning them.
// Manual installs (eg. /usr/local/bin or ~/bin) are not listed and keep self-updating.
var packageManagerPrefixes = []struct {
	prefix string
	name   string
}{
	{"/opt/homebrew/", "homebrew"},
	{"/usr/local/Cellar/", "homebrew"},
	{"/home/linuxbrew/.linuxbrew/", "homebrew"},
	{"/nix/store/", "nix"},
	{"/snap/", "snap"},
	{"/usr/bin/", "deb/rpm"},
	{"/usr/sbin/", "deb/rpm"},
}

// installedByPackageManager returns the package manager owning the running binary, or "" if none does
func installedByPackageManager() string {
	exePath, err := os.Executable()
	if err != nil {
		debug.Log.Error("failed to determine binary location: %v", err)
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	return packageManagerFor(exePath)
}

func packageManagerFor(exePath string) string {
	for _, p := range packageManagerPrefixes {
		if strings.HasPrefix(exePath, p.prefix) {
			return p.name
		}
	}
	return ""
}

func (s *Service) Name() string {
	return service.Update
}
