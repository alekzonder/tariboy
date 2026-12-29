package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"gopkg.in/yaml.v3"
)

// Settings retains the original document so an edit preserves comments and omitted defaults.
type Settings struct {
	Path, Revision string
	Fields         map[string]string
	data           []byte
}

func ReadSettings(path string) (Settings, error) {
	data, err := readFile(path, false, syscall.O_NOFOLLOW)
	if err != nil {
		return Settings{}, err
	}
	doc := Settings{Path: path, Revision: fmt.Sprintf("%x", sha256.Sum256(data)), data: data, Fields: map[string]string{}}
	var file Config
	if err = decode(&file, data); err != nil {
		return Settings{}, err
	}
	node, err := document(data)
	if err != nil {
		return Settings{}, err
	}
	if err = collect(node, "", doc.Fields); err != nil {
		return Settings{}, err
	}
	// Match typed startup values without adding omitted keys to the file.
	values := file.Values()
	for key := range doc.Fields {
		if value, ok := values[key]; ok {
			doc.Fields[key] = value
		} else {
			delete(doc.Fields, key)
		}
	}
	return doc, nil
}

func document(data []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	return root.Content[0], nil
}

func collect(n *yaml.Node, prefix string, out map[string]string) error {
	if n.Kind != yaml.MappingNode {
		return errors.New("expected a configuration mapping")
	}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Value == "<<" || strings.Contains(k.Value, ".") {
			return errors.New("unsupported YAML key")
		}
		name := prefix + k.Value
		// Component keys contain dots and are configured only in the host YAML.
		switch name {
		case "logging.components", "logging.console.components", "telemetry.local.components", "telemetry.otlp.components":
			continue
		}
		switch v.Kind {
		case yaml.MappingNode:
			if err := collect(v, name+".", out); err != nil {
				return err
			}
		case yaml.ScalarNode:
			if v.Tag != "!!null" {
				out[name] = v.Value
			}
		default:
			return errors.New("expected scalar settings without aliases")
		}
	}
	return nil
}

// Values returns only YAML settings. Credentials stay in files on the host.
func (c Config) Values() map[string]string {
	c.Logging.Level = strings.ToLower(c.Logging.Level)
	var root yaml.Node
	result := map[string]string{}
	if root.Encode(c) != nil || collect(&root, "", result) != nil {
		return nil
	}
	for _, k := range []string{"proxy.enabled", "proxy.openai_key_file", "proxy.anthropic_key_file", "telemetry.otlp.token_file", "telemetry.otlp.endpoint"} {
		delete(result, k)
	}
	if !c.Proxy.ExplicitRates {
		delete(result, "proxy.input_per_million")
		delete(result, "proxy.output_per_million")
	}
	return result
}

func (d Settings) Resolve(args []string) (Config, error) {
	c, err := load(args, d.data)
	if err == nil && c.File != d.Path {
		err = errors.New("configuration path changed")
	}
	if err == nil {
		err = c.Proxy.CheckStartup()
	}
	return c, err
}

func setField(n *yaml.Node, key, value, full string) error {
	head, tail, _ := strings.Cut(key, ".")
	i := 0
	for i < len(n.Content) && n.Content[i].Value != head {
		i += 2
	}
	if i == len(n.Content) {
		if value == "" {
			return nil
		}
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: head}, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
	}
	field := n.Content[i+1]
	if tail != "" {
		if field.Kind != yaml.MappingNode {
			return errors.New("expected mapping")
		}
		if err := setField(field, tail, value, full); err != nil {
			return err
		}
		if len(field.Content) > 0 {
			return nil
		}
	} else if value != "" {
		tag := "!!str"
		switch full {
		case "proxy.transcript_bodies", "tracing.enabled", "logging.console.enabled", "telemetry.otlp.logs", "telemetry.otlp.traces":
			if value != "true" && value != "false" {
				return errors.New("invalid boolean")
			}
			tag = "!!bool"
		case "proxy.input_per_million", "proxy.output_per_million", "proxy.agent_budget", "proxy.iteration_budget":
			num, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return err
			}
			value = strconv.FormatFloat(num, 'g', -1, 64)
			tag = "!!float"
			if !strings.ContainsAny(value, ".eE") {
				tag = "!!int"
			}
		case "mail.max_queue_size", "mail.page_size", "mail.batch_size", "mail.max_attempts", "mail.error_max_attempts", "logging.rotation.max_files", "logging.rotation.max_age_days", "operations.retention.history_days", "operations.retention.logs_days":
			num, err := strconv.Atoi(value)
			if err != nil {
				return err
			}
			value = strconv.Itoa(num)
			tag = "!!int"
		}
		field.Kind, field.Tag, field.Value, field.Style = yaml.ScalarNode, tag, value, 0
		return nil
	}
	n.Content = append(n.Content[:i], n.Content[i+2:]...)
	return nil
}

var ErrConflict = errors.New("configuration changed")

func (d Settings) Update(args []string, changes map[string]string) (Config, error) {
	root, err := document(d.data)
	if err != nil {
		return Config{}, err
	}
	keys := Config{Proxy: Proxy{ExplicitRates: true}}.Values()
	for key, v := range changes {
		if _, ok := keys[key]; !ok || len(v) > 8192 || strings.ContainsAny(v, "\r\n\x00") {
			return Config{}, errors.New("invalid setting")
		}
		if err := setField(root, key, v, key); err != nil {
			return Config{}, err
		}
	}
	data, err := yaml.Marshal(root)
	if err != nil || len(data) > 1<<20 {
		return Config{}, errors.New("invalid configuration size")
	}
	d.data = data
	next, err := d.Resolve(args)
	if err != nil {
		return Config{}, err
	}
	f, err := os.CreateTemp(filepath.Dir(d.Path), ".settings-*")
	if err != nil {
		return Config{}, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return Config{}, err
	}
	current, err := ReadSettings(d.Path)
	if err != nil || current.Revision != d.Revision {
		return Config{}, ErrConflict
	}
	return next, os.Rename(f.Name(), d.Path)
}
