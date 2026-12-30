package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/promptkit"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
	"github.com/google/uuid"
)

type promptRef struct {
	Ref library.ResourceRef `json:"ref"`
}
type promptCopy struct {
	Ref  library.ResourceRef `json:"ref"`
	Name string              `json:"name,omitempty"`
}
type promptCreate struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Body        string `json:"body"`
}
type promptEdit struct {
	Ref         library.ResourceRef `json:"ref"`
	Description string              `json:"description,omitempty"`
	Body        string              `json:"body"`
}
type promptDetail struct {
	Entry library.LibraryEntry `json:"entry"`
	Body  string               `json:"body"`
}

var errPromptChanged = errors.New("prompt unavailable or revision changed")
var errInvalidPrompt = errors.New("invalid prompt or too large for RPC")

func decodePrompt(id, name string, raw []byte) (promptDetail, error) {
	p, err := promptkit.Parse(raw)
	if err != nil || p.Name != name || library.PublicDescription(name) != name || library.PublicDescription(p.Description) != p.Description {
		return promptDetail{}, errInvalidPrompt
	}
	ref := library.ResourceRef{SourceID: id, Kind: "prompt", Path: "prompts/" + name + ".md", Revision: fmt.Sprintf("%x", sha256.Sum256(raw))}
	out := promptDetail{Entry: library.LibraryEntry{Ref: ref, Name: name, Description: p.Description, Writable: id == "my", Status: "ready"}, Body: p.Body}
	// Leave room for the invocation envelope and the catalog page.
	if b, _ := json.Marshal(out); len(b) > 900<<10 || len(p.Description) > 16<<10 {
		return promptDetail{}, errInvalidPrompt
	}
	return out, nil
}

// Open one directory at a time and pin the same inode across validation and use.
func (s *server) promptDir(root string, create bool) (*os.Root, error) {
	base := s.root
	// Read registered external sources one component at a time, never create there.
	if !create {
		base = "/"
	}
	rel, err := filepath.Rel(base, filepath.Join(root, "prompts"))
	if err != nil || !filepath.IsLocal(rel) {
		return nil, errPromptChanged
	}
	parent, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if create {
			if err := parent.Mkdir(part, 0700); err != nil && !os.IsExist(err) {
				parent.Close()
				return nil, err
			}
		}
		info, err := parent.Lstat(part)
		if err != nil || !info.IsDir() {
			parent.Close()
			return nil, errPromptChanged
		}
		next, err := parent.OpenRoot(part)
		parent.Close()
		if err != nil {
			return nil, err
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			next.Close()
			return nil, errPromptChanged
		}
		parent = next
	}
	return parent, nil
}

func readPrompt(box *os.Root, id, name string) (promptDetail, error) {
	if !stores.ValidName(name) {
		return promptDetail{}, errPromptChanged
	}
	before, err := box.Lstat(name + ".md")
	if err != nil || !before.Mode().IsRegular() {
		return promptDetail{}, errPromptChanged
	}
	file, err := box.OpenFile(name+".md", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return promptDetail{}, errPromptChanged
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, before) || info.Size() > promptkit.MaxBytes {
		return promptDetail{}, errPromptChanged
	}
	raw, err := io.ReadAll(io.LimitReader(file, promptkit.MaxBytes+1))
	if err != nil {
		return promptDetail{}, errPromptChanged
	}
	return decodePrompt(id, name, raw)
}

func (s *server) promptEntry(id, root, name string) (library.LibraryEntry, error) {
	box, err := s.promptDir(root, false)
	if err != nil {
		return library.LibraryEntry{}, err
	}
	defer box.Close()
	p, err := readPrompt(box, id, name)
	return p.Entry, err
}

func checkedPrompt(box *os.Root, ref library.ResourceRef) (promptDetail, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(ref.Path, "prompts/"), ".md")
	p, err := readPrompt(box, ref.SourceID, name)
	if err != nil || p.Entry.Ref != ref {
		return promptDetail{}, errPromptChanged
	}
	return p, nil
}

func (s *server) showPrompt(ctx context.Context, in promptRef) (promptDetail, error) {
	ref := in.Ref
	root, err := s.FileRoot(ref.SourceID)
	if err != nil || ref.Kind != "prompt" {
		return promptDetail{}, errPromptChanged
	}
	box, err := s.promptDir(root, false)
	if err != nil {
		return promptDetail{}, errPromptChanged
	}
	defer box.Close()
	return checkedPrompt(box, ref)
}

func (s *server) createPrompt(ctx context.Context, in promptCreate) (library.LibraryEntry, error) {
	return s.writePrompt(ctx, nil, &in)
}

func (s *server) editPrompt(ctx context.Context, in promptEdit) (library.LibraryEntry, error) {
	return s.writePrompt(ctx, &in.Ref, &promptCreate{Description: in.Description, Body: in.Body})
}

func (s *server) copyPrompt(ctx context.Context, in promptCopy) (library.LibraryEntry, error) {
	src, err := s.showPrompt(ctx, promptRef{in.Ref})
	if err != nil {
		return library.LibraryEntry{}, err
	}
	if in.Name == "" {
		in.Name = src.Entry.Name
	}
	return s.createPrompt(ctx, promptCreate{in.Name, src.Entry.Description, src.Body})
}

func (s *server) deletePrompt(ctx context.Context, in promptRef) (library.LibraryEntry, error) {
	return s.writePrompt(ctx, &in.Ref, nil)
}

func (s *server) writePrompt(ctx context.Context, ref *library.ResourceRef, in *promptCreate) (library.LibraryEntry, error) {
	var zero library.LibraryEntry
	unlock, err := s.Registry.Lock(ctx)
	if err != nil {
		return zero, err
	}
	defer unlock()
	if ref != nil && ref.SourceID != "my" {
		return zero, errors.New("only local prompts can be changed")
	}
	root, _ := s.FileRoot("my")
	box, err := s.promptDir(root, ref == nil)
	if err != nil {
		return zero, err
	}
	defer box.Close()
	if ref != nil {
		old, err := checkedPrompt(box, *ref)
		if err != nil {
			return zero, err
		}
		if in == nil {
			return old.Entry, box.Remove(old.Entry.Name + ".md")
		}
		in.Name = old.Entry.Name
	}
	raw, err := promptkit.Marshal(promptkit.Prompt{Name: in.Name, Description: in.Description, Body: in.Body})
	if err != nil {
		return zero, errInvalidPrompt
	}
	out, err := decodePrompt("my", in.Name, raw)
	if err != nil {
		return zero, err
	}
	if err = publishPrompt(box, in.Name+".md", raw, ref != nil); err != nil {
		return zero, err
	}
	return out.Entry, nil
}

func publishPrompt(box *os.Root, name string, raw []byte, replace bool) error {
	tmp := ".prompt-" + uuid.NewString()
	f, err := box.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer box.Remove(tmp)
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if replace {
		return box.Rename(tmp, name)
	}
	if err = box.Link(tmp, name); os.IsExist(err) {
		return errors.New("local prompt already exists")
	}
	return err
}
