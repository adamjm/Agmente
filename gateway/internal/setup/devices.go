package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/server"
	"acpcode/gateway/internal/store"
)

// MissingConfig says that there is no config file yet and how to make one. It is "" when there is a
// file, or when the trouble is something else, which the loader names.
func MissingConfig(cfgPath, home string) string {
	path, err := configPath(cfgPath, home)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return fmt.Sprintf("There is no config file at %s. Run %s setup to make one.", path, command(path, home))
}

// DevicesList is `devices`: each phone that may connect, its name, when it was paired, and whether
// it can approve changes. It prints ids and names, never a token or a hash.
func DevicesList(cfgPath, home string, out, errOut io.Writer) int {
	path, err := configPath(cfgPath, home)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 2
	}
	if missing := MissingConfig(path, home); missing != "" {
		fmt.Fprintln(errOut, missing)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(errOut, strings.Join(refusalLines(err), "\n"))
		return 1
	}
	if len(cfg.Tokens) == 0 {
		fmt.Fprintln(out, "No phone is paired. Pair one with acpcode-gateway pair.")
		return 0
	}
	named := map[string]devices.Device{}
	if devs, err := devices.Read(cfg.StateDir); err == nil {
		for _, d := range devs {
			named[d.ID] = d
		}
	}
	keyed := deviceKeyed(cfg.StateDir)
	fmt.Fprintf(out, "%-28s %-22s %-22s %s\n", "ID", "NAME", "PAIRED", "CAN APPROVE CHANGES")
	for _, t := range cfg.Tokens {
		name, paired := "-", "in the config file"
		if d, ok := named[t.ID]; ok {
			name = d.Name
			if name == "" {
				name = "-"
			}
			paired = d.Created
			if paired == "" {
				paired = "-"
			}
		}
		can := "no"
		if t.Scope == config.ScopeFull && keyed[t.ID] {
			can = "yes"
		}
		fmt.Fprintf(out, "%-28s %-22s %-22s %s\n", t.ID, name, paired, can)
	}
	return 0
}

// DevicesRemove is `devices remove <id>`. It asks first (--yes skips the question). The phone's
// token leaves devices.json; its signing key is revoked and its push token dropped, the same way a
// running gateway does when it reloads (server.ForgetDevice). A running gateway is told to reload.
func DevicesRemove(cfgPath, home, id string, yes bool, in io.Reader, out, errOut io.Writer) int {
	path, err := configPath(cfgPath, home)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 2
	}
	if missing := MissingConfig(path, home); missing != "" {
		fmt.Fprintln(errOut, missing)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(errOut, strings.Join(refusalLines(err), "\n"))
		return 1
	}
	devs, err := devices.Read(cfg.StateDir)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	var dev *devices.Device
	for i := range devs {
		if devs[i].ID == id {
			dev = &devs[i]
		}
	}
	if dev == nil {
		for _, t := range cfg.FileTokens {
			if t.ID == id {
				fmt.Fprintf(errOut, "%s is in the config file, not in the devices list. Remove its entry from the config file by hand, then run doctor.\n", id)
				return 1
			}
		}
		fmt.Fprintf(errOut, "No paired phone has the id %s. Run devices to see the ids.\n", id)
		return 1
	}
	if !yes {
		label := dev.Name
		if label == "" {
			label = dev.ID
		}
		fmt.Fprintf(out, "Remove %s? It will no longer connect, and its key will stop approving changes. [y/N]: ", label)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(errOut, "Not removed: the answer was not yes. To remove without the question, add --yes.")
			return 1
		}
	}
	if _, err := devices.Remove(cfg.StateDir, id); err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	if pid, ok := RunningGateway(cfg.StateDir); ok {
		if startedBeforeChange(cfg.StateDir, path) {
			// It may still hold the phone in an older config file, so a reload is not enough.
			_ = syscall.Kill(pid, syscall.SIGHUP)
			fmt.Fprintf(out, "Removed %s. The running gateway (pid %d) started before the config last changed. Restart it now, so that it forgets the phone.\n", id, pid)
			return 0
		}
		if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
			fmt.Fprintf(errOut, "removed, but the running gateway could not be told: %v. Restart it.\n", err)
			return 1
		}
		fmt.Fprintf(out, "Removed %s. The running gateway (pid %d) was told to reload, and has closed its connections.\n", id, pid)
		return 0
	}
	if err := forgetWhileStopped(cfg.StateDir, dev.Identity, id); err != nil {
		fmt.Fprintf(errOut, "Removed %s from the list, but its key or push token could not be dropped: %v. Run doctor.\n", id, err)
		return 1
	}
	fmt.Fprintf(out, "Removed %s. No gateway is running, so its key and push token were dropped now.\n", id)
	return 0
}

// forgetWhileStopped drops a removed phone's key and push token when no gateway is running. It opens
// the database only when there is one; with none there is nothing to drop.
func forgetWhileStopped(stateDir, identity, id string) error {
	path := filepath.Join(stateDir, "gateway.db")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	return server.ForgetDevice(context.Background(), db, identity, id)
}
