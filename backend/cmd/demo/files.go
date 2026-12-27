package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var unsafeFiles = errors.New("unsafe demo directories, marker, or TLS files")

func physicalDir(path string) bool {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "?#\x00") {
		return false
	}
	canonical, err := filepath.EvalSymlinks(path)
	return err == nil && path == canonical
}

func checkFiles(dir, dist string) (tls.Certificate, error) {
	var empty tls.Certificate
	if !physicalDir(dir) || !physicalDir(dist) {
		return empty, unsafeFiles
	}
	a, b := strings.ToLower(dir)+"/", strings.ToLower(dist)+"/"
	if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		return empty, unsafeFiles
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !owned(info) || info.Mode().Perm() != 0700 {
		return empty, unsafeFiles
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return empty, unsafeFiles
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !owned(info) {
			return empty, unsafeFiles
		}
		if info.IsDir() && strings.HasPrefix(entry.Name(), ".") {
			continue // The launcher may build in a private subdirectory.
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
			return empty, unsafeFiles
		}
		if entry.Name() == "localhost-key.pem" || strings.HasPrefix(entry.Name(), "demo.db") {
			if info.Mode().Perm()&0077 != 0 {
				return empty, unsafeFiles
			}
		}
	}
	marker, err := os.ReadFile(filepath.Join(dir, ".dengovod-demo"))
	if err != nil || string(marker) != "dengovod-demo-v1\n" {
		return empty, unsafeFiles
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "localhost.pem"), filepath.Join(dir, "localhost-key.pem"))
	if err != nil {
		return empty, unsafeFiles
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return empty, unsafeFiles
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1"}); err != nil {
		return empty, unsafeFiles
	}
	return cert, nil
}

// Create with private permissions even when invoked outside the launcher.
func prepareDatabase(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		return file.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !owned(info) || info.Mode().Perm() != 0600 {
		return unsafeFiles
	}
	return nil
}

var publicFile = regexp.MustCompile(`^(index\.html|sw\.js|pwa-runtime\.js|manifest\.webmanifest|favicon\.svg|icons\.svg|workbox-[a-zA-Z0-9_-]+\.js|pwa-icons/[a-zA-Z0-9_-]+\.png|assets/[a-zA-Z0-9_.-]+\.(js|css|png|svg|jpe?g|webp|woff2?))$`)

// Freeze the small public build at startup. Later replacements, directory
// listings and files outside the build never participate in HTTP routing.
func loadDist(dist string) (map[string][]byte, error) {
	root, err := os.OpenRoot(dist)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(map[string][]byte)
	remaining := int64(64 << 20)
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (path == "." || path == "assets" || path == "pwa-icons") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !publicFile.MatchString(path) || !info.Mode().IsRegular() || !owned(info) || info.Size() > remaining {
			return unsafeFiles
		}
		content, err := root.ReadFile(path)
		if err != nil || bytes.HasPrefix(content, []byte("SQLite format 3\x00")) || bytes.Contains(content, []byte("PRIVATE KEY-----")) {
			return unsafeFiles
		}
		remaining -= int64(len(content))
		files["/"+path] = content
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, path := range []string{"/index.html", "/sw.js", "/manifest.webmanifest", "/pwa-runtime.js"} {
		if len(files[path]) == 0 {
			return nil, unsafeFiles
		}
	}
	return files, nil
}
