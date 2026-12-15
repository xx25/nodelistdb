package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nodelistdb/internal/database"
)

// Kinds of archive file.
const (
	kindNodelist  = "nodelist"
	kindPointlist = "pointlist"
	kindIgnored   = "ignored" // in the tree, but not something cmd/parser would pick up
)

// pointlistDir is the directory under the root that holds the pointlist tree.
const pointlistDir = "pointlists"

// archiveFile is one file of the archive and how the importer would treat it.
type archiveFile struct {
	Path    string // relative to the root, forward slashes
	Kind    string
	Network string

	// Pointlists only: what the directory says about the file.
	DirSource string // <source> directory
	DirYear   int    // <year> directory, 0 when it is not a year
}

var yearDirRe = regexp.MustCompile(`^(19[89][0-9]|20[0-9][0-9])$`)

// nodelistPattern is the filename gate cmd/parser applies to a network's
// files. It repeats the defaults of internal/config (finalizeNetworks):
// "nodelist*" for FidoNet, "<name>.DDD" for every other network.
func nodelistPattern(network string) *regexp.Regexp {
	if network == database.DefaultDomain {
		return regexp.MustCompile(`(?i)^nodelist`)
	}
	return regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(network) + `\.\d{3}$`)
}

// isNodelistFile is cmd/parser's isNodelistFile.
func isNodelistFile(path string, pattern *regexp.Regexp) bool {
	name := strings.ToLower(filepath.Base(path))
	name = strings.TrimSuffix(name, ".gz")
	if strings.HasSuffix(name, ".bad") {
		return false
	}
	return pattern.MatchString(name)
}

// walkArchive lists every regular file under the root (the current directory)
// in the order cmd/parser would meet them.
//
// Each top-level directory is one import run: `parser -network <dir>
// -recursive -path <root>/<dir>` for a network, `parser -pointlist -recursive`
// for the pointlist tree. Inside a run the order is filepath.Walk's, which is
// what decides who wins when two files claim the same date. A four-digit
// top-level directory is the old layout, FidoNet's years directly in the root.
func walkArchive() ([]archiveFile, error) {
	top, err := os.ReadDir(".")
	if err != nil {
		return nil, err
	}

	var files []archiveFile
	for _, entry := range top {
		name := entry.Name()
		if !entry.IsDir() {
			files = append(files, archiveFile{Path: name, Kind: kindIgnored})
			continue
		}

		if name == pointlistDir {
			found, err := walkPointlists(name)
			if err != nil {
				return nil, err
			}
			files = append(files, found...)
			continue
		}
		network := name
		if yearDirRe.MatchString(name) {
			network = database.DefaultDomain
		}
		found, err := walkNetwork(name, network)
		if err != nil {
			return nil, err
		}
		files = append(files, found...)
	}
	return files, nil
}

// walkNetwork is cmd/parser's findNodelistFiles for one network directory.
func walkNetwork(dir, network string) ([]archiveFile, error) {
	pattern := nodelistPattern(network)
	var files []archiveFile
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f := archiveFile{Path: filepath.ToSlash(path), Kind: kindIgnored, Network: network}
		if info.Mode().IsRegular() && isNodelistFile(path, pattern) {
			f.Kind = kindNodelist
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking %s: %w", dir, err)
	}
	return files, nil
}

// walkPointlists is cmd/parser's findPointlistFiles: every file but files.bbs
// is a candidate, wherever it sits. The network, series and year are read off
// pointlists/<network>/<source>/<year>/ where the path has them.
func walkPointlists(dir string) ([]archiveFile, error) {
	var files []archiveFile
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f := archiveFile{Path: filepath.ToSlash(path), Kind: kindPointlist}
		parts := strings.Split(f.Path, "/")
		if !info.Mode().IsRegular() || strings.EqualFold(parts[len(parts)-1], "files.bbs") {
			f.Kind = kindIgnored
		}
		if len(parts) > 1 {
			f.Network = parts[1]
		}
		if len(parts) > 2 {
			f.DirSource = parts[2]
		}
		if len(parts) > 3 && yearDirRe.MatchString(parts[3]) {
			f.DirYear, _ = strconv.Atoi(parts[3])
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking %s: %w", dir, err)
	}
	return files, nil
}
