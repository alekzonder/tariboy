// Command clientgen exports schemas and generates clients without starting a daemon.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/internal/clientgen"
	"github.com/alekzonder/tariboy/next/internal/contract"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func main() {
	log.SetFlags(0)
	peer := flag.Bool("peer", false, "generate the private Core Go client from local declarations")
	export := flag.String("export", "", "emit core, http or a provider contract (provider declarations on stdin)")
	input := flag.String("input", "", "OpenRPC or OpenAPI file or URL")
	lang := flag.String("lang", "", "go or ts")
	out := flag.String("out", "", "output directory")
	flag.Parse()
	if *peer {
		if *out == "" || *input != "" || *export != "" || *lang != "" || flag.NArg() != 0 {
			flag.Usage()
			os.Exit(2)
		}
		data, err := clientgen.GeneratePeer()
		if err != nil {
			log.Fatal(err)
		}
		if err := writeFiles(*out, "go", map[string][]byte{"peer": data}); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *export != "" && *input == "" && *lang == "" && *out == "" && flag.NArg() == 0 {
		raw, err := document(*export)
		if err != nil {
			log.Fatal(err)
		}
		var b bytes.Buffer
		if err = json.Indent(&b, raw, "", "  "); err != nil {
			log.Fatal(err)
		}
		if _, err = b.WriteTo(os.Stdout); err != nil {
			log.Fatal(err)
		}
		fmt.Println()
		return
	}
	if *input == "" || *out == "" || *export != "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	data, err := read(*input)
	if err != nil {
		log.Fatal(err)
	}
	files, err := clientgen.Generate(data, *lang)
	if err != nil {
		log.Fatal(err)
	}
	if err = writeFiles(*out, *lang, files); err != nil {
		log.Fatal(err)
	}
}

func document(owner string) ([]byte, error) {
	if owner == "http" {
		return transport.OpenAPI(0)
	}
	if owner == "core" {
		d, err := transport.CoreDocument()
		if err != nil {
			return nil, err
		}
		return json.Marshal(d)
	}
	if !moduleproto.ValidName(owner) {
		return nil, errors.New("invalid provider name")
	}
	var c moduleproto.Contract
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&c); err != nil {
		return nil, err
	}
	doc, err := contract.Build(owner, map[string]contract.Source{owner: {Version: c.Version, Methods: c.Methods}})
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func read(path string) ([]byte, error) {
	var r io.ReadCloser
	var err error
	if strings.Contains(path, "://") {
		r, err = download(path)
	} else {
		r, err = os.Open(path)
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if len(data) > limit {
		return nil, errors.New("contract exceeds 16 MiB")
	}
	return data, err
}

func download(path string) (io.ReadCloser, error) {
	u, err := url.Parse(path)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
		return nil, errors.New("expected a URL without credentials, query or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, errors.New("use HTTPS or a loopback IP")
	}
	authenticated := os.Getenv("TARIBOY_CONTRACT_URL") == path
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if file := os.Getenv("TARIBOY_CA_CERT"); authenticated && file != "" {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		conf.RootCAs = x509.NewCertPool()
		if !conf.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid CA")
		}
	}
	if cert, key := os.Getenv("TARIBOY_CLIENT_CERT"), os.Getenv("TARIBOY_CLIENT_KEY"); authenticated && (cert != "" || key != "") {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, err
		}
		conf.Certificates = []tls.Certificate{pair}
	}
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: conf}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("GET", path, nil)
	if err != nil {
		return nil, err
	}
	if token := os.Getenv("TARIBOY_TOKEN"); authenticated && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("contract HTTP status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func writeFiles(dir, lang string, files map[string][]byte) error {
	for name := range files {
		dest := filepath.Join(dir, name)
		if err := os.MkdirAll(dest, 0755); err != nil {
			return err
		}
		info, err := os.Lstat(dest)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("unsafe output directory %s", dest)
		}
		path := filepath.Join(dest, "client."+lang)
		if info, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe output %s", path)
		}
		old, err := os.ReadFile(path)
		if err != nil || !bytes.HasPrefix(old, []byte(clientgen.Banner)) {
			return fmt.Errorf("refusing to overwrite %s", path)
		}
	}
	for name, data := range files {
		path := filepath.Join(dir, name, "client."+lang)
		if err := save(path, data); err != nil {
			return err
		}
	}
	return nil
}

func save(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".client-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Chmod(f.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
