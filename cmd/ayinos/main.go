package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"ayinos/axis"
)

func run(args []string, out io.Writer) error {
	if len(args) >= 3 && (args[0] == "--socket" || args[0] == "--addr") {
		args = append(append([]string{}, args[2:]...), args[:2]...)
	}
	if len(args) == 0 {
		return errors.New("usage: ayinos version | strata | inspect | profile-check | health | envoys | run | attach | adopt | handoff | cancel")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "envoys", "run", "attach", "adopt", "handoff", "cancel":
		return directDrive(args[0], args[1:], out)
	case "strata":
		return strataCommand(args[1:], out)
	case "inspect":
		return inspect(args[1:], out)
	case "version":
		if len(args) != 1 {
			return errors.New("usage: ayinos version")
		}
		_, err := fmt.Fprintln(out, "ayinos v0.2")
		return err
	case "profile-check":
		p := flags.String("profile", "prod", "instance profile")
		dir := flags.String("data-dir", "/srv/data/ayinos", "existing instance data directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected profile-check argument")
		}
		if err := axis.InstanceProfile(*p).ValidateDataDir(*dir); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, *p)
		return err
	case "health":
		addr := flags.String("addr", "http://127.0.0.1:8780", "Cockpit origin")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected health argument")
		}
		client := http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get(strings.TrimRight(*addr, "/") + "/api/v1/health")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("health: %s", resp.Status)
		}
		var health struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health); err != nil {
			return err
		}
		if health.Status != "ok" {
			return errors.New("unhealthy response")
		}
		return json.NewEncoder(out).Encode(health)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
