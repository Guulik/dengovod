// Package rules supplies one immutable operator policy per play request.
// No financial code depends on the file or on its availability.
package rules

import (
	"bytes"
	"io"
	"log"
	"os"
	"sync"

	"go.yaml.in/yaml/v3"
)

type Flags struct {
	Achievements bool `json:"achievements"`
	Boss         bool `json:"boss"`
	Challenges   bool `json:"challenges"`
}

type Source struct {
	path     string
	mu       sync.Mutex
	current  Flags
	previous []byte
	failed   bool
}

func New(path string) *Source {
	s := &Source{path: path}
	s.Snapshot()
	return s
}

// Snapshot checks only the local, operator-selected file. The lock
// serializes reads and replacements. A failed update changes no flags.
func (s *Source) Snapshot() Flags {
	if s == nil || s.path == "" {
		return Flags{Achievements: true, Boss: true, Challenges: true}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := read(s.path)
	if ok && bytes.Equal(data, s.previous) && s.previous != nil {
		s.failed = false
		return s.current
	}
	if ok {
		if flags, valid := parse(data); valid {
			s.previous, s.current, s.failed = data, flags, false
			return flags
		}
	}
	if !s.failed {
		log.Print("play rules unavailable or invalid, retaining last valid settings")
		s.failed = true
	}
	return s.current
}

const limit = 8192

func read(path string) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	return data, err == nil && len(data) > 0 && len(data) <= limit
}

// Require a full document of literal booleans. In particular, a partial
// save, a quoted "false", a second document or a typo is never a disable.
func parse(data []byte) (Flags, bool) {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(data))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(new(yaml.Node)) != io.EOF {
		return Flags{}, false
	}
	root := doc.Content[0]
	var flags Flags
	fields := map[string]*bool{"achievements": &flags.Achievements, "boss": &flags.Boss, "challenges": &flags.Challenges}
	if root.Kind != yaml.MappingNode || root.ShortTag() != "!!map" || len(root.Content) != 2*len(fields) {
		return Flags{}, false
	}
	for i := 0; i < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		dst := fields[k.Value]
		if dst == nil || k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" ||
			v.Kind != yaml.ScalarNode || v.ShortTag() != "!!bool" || (v.Value != "true" && v.Value != "false") {
			return Flags{}, false
		}
		*dst = v.Value == "true"
		delete(fields, k.Value)
	}
	return flags, true
}
