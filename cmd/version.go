package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/fynelabs/selfupdate"
	"github.com/spf13/cobra"
)

func jsonEncoder(w io.Writer) *json.Encoder {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Show version information",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return emit(cmd, map[string]any{"version": Version, "commit": CommitHash, "build_time": BuildTime},
			func(o io.Writer) { fmt.Fprintln(o, Version) })
	},
}

// Release coordinates for self-update.
const (
	releaseOwner = "Muriano"
	releaseRepo  = "git-workspace"
)

var selfUpdateCheck bool

var selfUpdateCmd = &cobra.Command{
	Use:   "self-update",
	Short: "Replace this binary with the latest GitHub release",
	Long:  "Downloads git-workspace-<os>-<arch> from the latest release. Installed with Homebrew? Prefer `brew upgrade git-workspace`.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		asset := fmt.Sprintf("git-workspace-%s-%s", runtime.GOOS, runtime.GOARCH)
		base := fmt.Sprintf("https://github.com/%s/%s/releases/latest/download/", releaseOwner, releaseRepo)
		url := base + asset
		if selfUpdateCheck {
			return emit(cmd, map[string]any{"current": Version, "url": url}, func(o io.Writer) {
				fmt.Fprintf(o, "current %s\nwould download %s\n", Version, url)
			})
		}
		body, err := download(url)
		if err != nil {
			return err
		}
		sums, err := download(base + "checksums.txt")
		if err != nil {
			return fmt.Errorf("cannot verify the download: %w", err)
		}
		want := ""
		for _, l := range strings.Split(string(sums), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[1] == asset {
				want = f[0]
			}
		}
		got := sha256.Sum256(body)
		if want == "" || hex.EncodeToString(got[:]) != want {
			return fmt.Errorf("checksum mismatch for %s: not applied", asset)
		}
		if err := selfupdate.Apply(bytes.NewReader(body), selfupdate.Options{}); err != nil {
			if rerr := selfupdate.RollbackError(err); rerr != nil {
				return fmt.Errorf("update failed and rollback failed: %v", rerr)
			}
			return err
		}
		return emit(cmd, map[string]any{"updated": true, "from": Version}, func(o io.Writer) {
			fmt.Fprintf(o, "updated (was %s)\n", Version)
		})
	},
}

func download(url string) ([]byte, error) {
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}

func init() {
	selfUpdateCmd.Flags().BoolVar(&selfUpdateCheck, "check", false, "only print what would be downloaded")
	rootCmd.AddCommand(versionCmd, selfUpdateCmd)
}
