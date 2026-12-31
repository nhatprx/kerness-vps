package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type object = map[string]any

// network joins the app and its databases. It is made by the script, so both can come and go.
const network = "vps-app"

func networks() object { return object{network: object{"name": network, "external": true}} }

// logging keeps the output of an app from filling the disk of its project.
func logging() object {
	return object{"driver": "json-file", "options": object{"max-size": "10m", "max-file": "3"}}
}

// literal keeps Compose from filling something in. It does that with every text of a model.
func literal(text string) string { return strings.ReplaceAll(text, "$", "$$") }

func environment(env map[string]string) object {
	out := object{}
	for name, value := range env {
		out[name] = literal(value)
	}
	return out
}

// imageOf names an image. The version comes first, so that the script knows which ones it may delete.
func imageOf(version int) string { return "vps-app:" + strconv.Itoa(version) }

func slotPort(slot int) string { return "6100" + strconv.Itoa(slot) }

// container is the model of an app with one image, from a Dockerfile or Railpack. Only this project can reach its port.
func container(version, slot, port int, env map[string]string) object {
	all := map[string]string{"PORT": strconv.Itoa(port)}
	maps.Copy(all, env)
	return object{
		"services": object{"app": object{
			"image": imageOf(version), "restart": "unless-stopped", "environment": environment(all), "logging": logging(),
			"ports":    []object{{"target": port, "published": slotPort(slot), "host_ip": "127.0.0.1", "protocol": "tcp"}},
			"volumes":  []object{{"type": "volume", "source": "data", "target": "/data"}},
			"networks": object{network: nil},
		}},
		"networks": networks(),
		"volumes":  object{"data": object{"name": "vps-app-data", "external": true}},
	}
}

// envFile writes variables so that Compose reads each value as it is.
func envFile(env map[string]string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`)
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(&b, "%s=\"%s\"\n", name, escape.Replace(env[name]))
	}
	return b.String()
}

var errBadModel = errors.New("Compose did not answer with a file that the VPS understands")

// composed takes over a model that Compose has made out of the file in the repository. It goes back to the same project
// only, so nothing in it has to be forbidden: whoever can push has all rights in the project anyway. What it says is
// data all the same, and nothing of it is used on the VPS.
//
// With isBuild the services keep how their images are made. Without it they only use those of this version. built are the
// names of these images.
func composed(text string, version, port int, env map[string]string, isBuild bool) (model object, built []string, err error) {
	d := json.NewDecoder(bytes.NewReader([]byte(text)))
	d.UseNumber()
	if err := d.Decode(&model); err != nil {
		return nil, nil, errBadModel
	}
	services, ok := model["services"].(object)
	if !ok || len(services) == 0 {
		return nil, nil, errors.New("The Compose file has no services")
	}
	isOpen := false
	for i, name := range slices.Sorted(maps.Keys(services)) {
		service, ok := services[name].(object)
		if !ok {
			return nil, nil, errBadModel
		}
		if service["build"] != nil {
			image := imageOf(version) + "-" + strconv.Itoa(i)
			service["image"], built = image, append(built, image)
			if !isBuild {
				delete(service, "build")
			}
			delete(service, "pull_policy") // of an image that is only here
			// The code of the repository gets the variables as it would from a Dockerfile alone.
			own, _ := service["environment"].(object)
			all := environment(env)
			maps.Copy(all, own)
			service["environment"] = all
		}
		if service["logging"] == nil {
			service["logging"] = logging()
		}
		mode, _ := service["network_mode"].(string)
		if mode == "" {
			joined, _ := service["networks"].(object)
			if joined == nil {
				joined = object{"default": nil}
			}
			joined[network] = nil
			service["networks"] = joined
		}
		isOpen = isOpen || mode == "host" || opens(service, port)
	}
	if !isOpen {
		return nil, nil, fmt.Errorf(`No service in the Compose file opens port %d. Add it to "ports", such as "%d:80", or change the port of the app`, port, port)
	}
	all, _ := model["networks"].(object)
	if all == nil {
		all = object{}
	}
	maps.Copy(all, networks())
	model["networks"] = all
	return model, built, nil
}

func opens(service object, port int) bool {
	ports, _ := service["ports"].([]any)
	return slices.ContainsFunc(ports, func(one any) bool {
		p, _ := one.(object)
		return fmt.Sprint(p["published"]) == strconv.Itoa(port) && (p["protocol"] == nil || p["protocol"] == "tcp")
	})
}
