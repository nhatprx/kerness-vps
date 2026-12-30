package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// keyValue and the name of a VPS are a value next to our entry in the list of apps, with the public key of that VPS. So
// everybody can know which key of VPS Connect is for which VPS, and only administrators can change it.
const keyValue = "Key of "

func (in installer) recordKey(name string, client tunnel.Client) error {
	key, err := in.pc.machine.open(appsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(keyValue+name, client.ServerKey.String())
}

// recordKeyOfAgent is for an installation from before 1.1.0, which wrote down nothing.
func (in installer) recordKeyOfAgent() error {
	if exists(in.key(plan{Name: usualName}, "")) { // the agent can still be for the VPS before this one
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(in.agentDir(), agentKey))
	if err != nil {
		return nil // there is no agent yet
	}
	client, err := tunnel.ParseClient(string(raw))
	if err != nil {
		return nil // it is damaged, which is not for here to say
	}
	return in.recordKey(usualName, client)
}

// recordedKey knows only the public key of the VPS. isThere is false without a record, or with one that is damaged.
func (in installer) recordedKey(name string) (client tunnel.Client, isThere bool) {
	text, err := in.pc.machine.value(appsKey, keyValue+name)
	return client, err == nil && client.ServerKey.UnmarshalText([]byte(text)) == nil
}

// recordTrace is the last one of a VPS: another try after a failure still needs to know the key.
func (in installer) recordTrace(name string) trace {
	return trace{
		name: "Its entry in the registry",
		found: func(context.Context) (list []finding, err error) {
			isThere, err := in.pc.machine.hasValue(appsKey, keyValue+name)
			if isThere {
				list = append(list, finding{text: `the value "` + keyValue + name + `", in HKEY_LOCAL_MACHINE\` + appsKey})
			}
			return list, err
		},
		remove: func(context.Context, *terminal.Step) error {
			return in.pc.machine.deleteValue(appsKey, keyValue+name)
		},
	}
}

func (in installer) keyOf(_ context.Context, name string) (file string, isInUse bool, err error) {
	client, isKnown := in.recordedKey(name)
	if !isKnown {
		return "", false, notKnown(name)
	}
	people, err := in.pc.people()
	if err != nil {
		return "", false, err
	}
	for _, p := range people {
		if p.sid != in.pc.sid {
			continue
		}
		keys := p.keysOf([]tunnel.Client{client})
		if i := slices.IndexFunc(keys, func(k keyFile) bool { return k.isInUse }); i > 0 {
			keys = keys[i:]
		}
		if len(keys) > 0 {
			return filepath.Join(p.roaming, keys[0].name), keys[0].isInUse, nil
		}
	}
	return "", false, noKeyFor(name)
}

// readKeyFile does not leave the home folder on the way to a key that VPS Connect has. With administrator rights, a link in the
// place of that folder could lead to the key of the agent. Any other file is one that somebody has typed.
func (in installer) readKeyFile(file string) ([]byte, error) {
	people, err := in.pc.people()
	if err != nil {
		return nil, err
	}
	for _, p := range people {
		if !isInside(file, p.roaming) {
			continue
		}
		root, err := p.open(file)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		rel, err := filepath.Rel(root.Name(), file)
		if err != nil {
			return nil, err
		}
		raw, err := root.ReadFile(rel)
		return raw, inRoot(err, file)
	}
	return os.ReadFile(file)
}

// isUsing says whether VPS Connect in this folder has begun to use this key. Until then it can still answer with the VPS that
// it had before.
func isUsing(folder string, key []byte) bool {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return false
	}
	defer root.Close()
	now, err := root.ReadFile(currentIn(root, "."))
	return err == nil && string(now) == string(key)
}

// recordedKeys are those of all VPSs on this PC but one.
func (in installer) recordedKeys(except string) (keys []tunnel.Client) {
	key, err := in.pc.machine.open(appsKey, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	names, _ := key.ReadValueNames(-1)
	for _, value := range names {
		if name, isKey := strings.CutPrefix(value, keyValue); isKey && !strings.EqualFold(name, except) {
			if client, isThere := in.recordedKey(name); isThere {
				keys = append(keys, client)
			}
		}
	}
	return keys
}
