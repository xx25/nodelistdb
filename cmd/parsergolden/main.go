// Command parsergolden records what the nodelist and pointlist parsers make
// of a whole archive, so that a change to either parser can be shown to leave
// every file's output untouched, or to change exactly the files it meant to.
//
// It drives the parsers the way cmd/parser does (same file selection, same
// parser settings, same per-file import decisions) but writes nothing to a
// database: the result is a manifest, one JSON line per archive file, carrying
// the file's metadata as the parser read it and a hash over every row the
// parser emitted.
//
//	parsergolden run     -root ARCHIVE -out manifest.jsonl [-reuse]
//	parsergolden compare OLD.jsonl NEW.jsonl [-expected paths.txt] [-allow-columns a,b]
//	parsergolden detail  -root ARCHIVE PATH        rows of one file, one per line
//	parsergolden list    -root ARCHIVE [-kind nodelist]
//	parsergolden dump    -root ARCHIVE < paths     neutral rows for an outside comparer
//
// The archive is laid out as sync_nodelists.sh writes it:
//
//	<root>/<network>/<year>/<nodelist>.DDD.gz
//	<root>/pointlists/<network>/<source>/<year>/<NAME>.DDD.gz
//
// Paths are handed to the parsers relative to the root, because the nodelist
// parser reads a year out of the path it is given: with relative paths a
// manifest does not depend on where the archive happens to be mounted.
//
// That makes the manifest the bulk import's view. The year in the path also
// decides which zone and net a node gets when it stands before the first Zone
// line, and the nightly sync hands the parser a temporary path with no year
// in it. For the few lists that have such nodes (the manifest counts them in
// nodes_before_first_zone) the two views differ, and the manifest shows only
// the first.
//
// One parser per file is the nightly sync's view too; a bulk import reuses
// one parser for a whole directory. `run -reuse` does the same, and its
// manifest must equal the plain one.
//
// Nodelist text is other people's data. Manifests and dumps stay out of the
// repository.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "compare":
		err = cmdCompare(os.Args[2:])
	case "detail":
		err = cmdDetail(os.Args[2:])
	case "list":
		err = cmdList(os.Args[2:])
	case "dump":
		err = cmdDump(os.Args[2:])
	case "-h", "-help", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "parsergolden: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		if err == errDiffers {
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "parsergolden: %v\n", err)
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  parsergolden run     -root ARCHIVE [-out FILE] [-workers N] [-only REGEX] [-reuse]
  parsergolden compare OLD NEW [-expected FILE] [-allow-columns A,B]
  parsergolden detail  -root ARCHIVE PATH
  parsergolden list    -root ARCHIVE [-kind nodelist|pointlist|ignored]
  parsergolden dump    -root ARCHIVE      (paths on stdin, rows on stdout)

compare exits 0 when the manifests agree, or differ only in files named in
-expected or only in the columns named in -allow-columns; 1 when they differ
otherwise; 2 on any other failure.
`)
}
