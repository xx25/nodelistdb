package parser

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xx25/go-nodelist"
)

// yearlessHeaderYear dates a header comment that names no year, and a
// NODELIST.nnn no directory puts in one: those are lists of the late 1980s.
const yearlessHeaderYear = 1989

// ExtractDateFromFilename derives the nodelist date without parsing the file
// body (filename patterns, then header). Used by callers that want a cheap
// pre-check before a full parse (e.g. the -extract-points gate).
func (p *Parser) ExtractDateFromFilename(filePath string) (time.Time, int, error) {
	return p.extractDateFromFile(filePath)
}

// extractDateFromFile extracts the nodelist date from the filename or file header.
// It tries the file name and falls back to reading the file header.
func (p *Parser) extractDateFromFile(filePath string) (time.Time, int, error) {
	if name, ok := nodelist.ReadFileName(filepath.Base(filePath)); ok {
		// A name without the year: the path may have it.
		year := p.extractYearFromPath(filePath)
		if year == 0 {
			if name.Form == nodelist.NameNodelist {
				year = yearlessHeaderYear
			} else {
				// the day-number extension of the other networks' lists
				year = time.Now().UTC().Year()
			}
		}
		return name.Date(year), name.Day, nil
	}

	// Fallback: read file header
	file, err := os.Open(filePath)
	if err != nil {
		return time.Time{}, 0, err
	}
	defer file.Close()

	// Create reader that handles both regular and gzipped files
	var reader io.Reader = file
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			return time.Time{}, 0, fmt.Errorf("failed to create gzip reader for %s: %w", filePath, err)
		}
		defer gzipReader.Close()
		reader = gzipReader
	}

	scanner := bufio.NewScanner(reader)
	lineCount := 0
	for scanner.Scan() && lineCount < 20 {
		lineCount++
		line := scanner.Text()
		if strings.HasPrefix(line, ";A") || strings.HasPrefix(line, ";S") {
			if date, day, ok := nodelist.HeaderDate(line, yearlessHeaderYear); ok {
				return date, day, nil
			}
		}
	}

	return time.Time{}, 0, fmt.Errorf("no date found in filename or header")
}

// extractYearFromPath extracts a 4-digit year from the file path.
// It looks for patterns like "1989", "2024", etc. in the path.
func (p *Parser) extractYearFromPath(filePath string) int {
	// Look for 4-digit year in path
	yearRe := regexp.MustCompile(`\b(19[8-9]\d|20[0-5]\d)\b`)
	if matches := yearRe.FindStringSubmatch(filePath); len(matches) > 1 {
		year, _ := strconv.Atoi(matches[1])
		return year
	}

	// Look for 2-digit year in path
	year2Re := regexp.MustCompile(`\b([89]\d|[0-5]\d)\b`)
	if matches := year2Re.FindStringSubmatch(filepath.Base(filePath)); len(matches) > 1 {
		year, _ := strconv.Atoi(matches[1])
		if year < 50 {
			return 2000 + year
		}
		return 1900 + year
	}

	return 0
}
