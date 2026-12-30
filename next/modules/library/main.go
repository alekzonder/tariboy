package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/moduleproto/moduleconfig"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

//go:embed module.json
var manifestJSON []byte

var manifest = func() moduleproto.Manifest {
	var m moduleproto.Manifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		panic(err)
	}
	return m
}()

type server struct {
	*library.Catalog
	root string
}

func newServer(root string) *server {
	c := library.New(root, nil)
	s := &server{Catalog: c, root: root}
	c.PromptEntry = s.promptEntry
	c.LocalImages = localImages
	c.Inventory = inventory
	return s
}

func (s *server) loadConfig() error {
	type config struct {
		Sources struct {
			RestrictDirectory bool `yaml:"restrict_directory"`
		} `yaml:"sources"`
	}
	cfg, err := moduleconfig.Load(config{})
	if err != nil {
		return err
	}
	s.AllowExternalDirectories = !cfg.Sources.RestrictDirectory
	return nil
}

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}
func serve() error {
	root := os.Getenv("TARIBOY_MODULE_DATA_DIR")
	var reg rpckit.Registry
	s := newServer(root)
	contract, err := s.register(&reg)
	if err != nil {
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "--api-contract" {
		return json.NewEncoder(os.Stdout).Encode(contract)
	}
	if !filepath.IsAbs(root) {
		return errors.New("missing module data directory")
	}
	if err := s.loadConfig(); err != nil {
		return err
	}
	if err := contract.Register(&reg); err != nil {
		return err
	}
	if err := moduleproto.RegisterOperations(&reg); err != nil {
		return err
	}
	return moduleproto.Serve(context.Background(), manifest.Name, manifest.Version, &reg)
}
