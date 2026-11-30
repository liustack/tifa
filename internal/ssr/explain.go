package ssr

import (
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/liustack/beastjs"
)

// scriptError is an exception of the bundle's JavaScript that the bundle caught and reported in
// renderResult as "name: message", a newline and its stack trace. levels is the number of
// levels of the route tree that could show it in place of what failed, 0 when the bundle failed
// before it knew the route.
type scriptError struct {
	text   string
	levels int
}

func (e *scriptError) Error() string {
	head, _, _ := strings.Cut(e.text, "\n")
	return "ssr: render page: " + head
}

func (e *scriptError) Levels() int { return e.levels }

// Levels returns how many levels of the route tree could show the error a render of the bundle
// reported, and false when the bundle did not say, as for any error but one of the page's code.
// PlacedError.Level ranges below it. An error with a Levels method reports what it returns.
func Levels(err error) (int, bool) {
	var reported interface{ Levels() int }
	if errors.As(err, &reported) && reported.Levels() > 0 {
		return reported.Levels(), true
	}
	return 0, false
}

// explainedError is an error of the bundle's JavaScript with its stack trace, the places in it
// given in the sources, and for a missing require what to do.
type explainedError struct {
	err  error
	text string
}

func (e *explainedError) Error() string { return e.text }
func (e *explainedError) Unwrap() error { return e.err }

// bundlePlace matches a place in the bundle in a beastjs stack trace. beastjs names the bundle
// <eval>, and code that eval or Function runs <input>.
var bundlePlace = regexp.MustCompile(`<eval>:(\d+):(\d+)`)

// nodeModule matches a call of require that loads a Node module by its name.
var nodeModule = regexp.MustCompile("^require\\([\"`]([^\"`]*)[\"`]\\)")

// maxFrames is how many frames of a stack trace an error gives, the rest it counts. An error is
// explained after its render, outside the limits of the VM, so its cost must have a limit too.
const maxFrames = 64

// markEvery is how many code points apart the marks of a long line are.
const markEvery = 1024

// missingRequire is how beastjs reports a call of require, which it does not have.
const missingRequire = "ReferenceError: 'require' is not defined"

// nodeModuleUsed ends the message of the error that the stand-in of a Node module throws when a
// render uses one of its exports, see nodeHelperCode in the tifa Vite plugin.
const nodeModuleUsed = ", was used on the server, which has no Node modules"

// sources turns places in the bundle into places in the files it came from, by the source map
// of the bundle. The first time it is used, on the first error, it indexes the lines of the
// bundle and decodes the map. Each place then costs at most markEvery code points of a line.
type sources struct {
	code string // the bundle
	raw  []byte // its source map, nil without one
	// fetch gives the source map in base64, which decode asks for when raw is nil. Nil without one.
	fetch func() string

	once   sync.Once
	starts []int          // where each line of the bundle starts in code
	marks  map[int][]mark // by line, for lines longer than markEvery code points
	files  []string
	lines  [][]segment // by line of the bundle, in the order of the column
}

// mark is where code point k*markEvery of a long line is, for the kth mark of the line: its
// offset in the bundle and its column in UTF-16 units.
type mark struct {
	offset, units int
}

// segment says that the bundle from column on comes from line and column of files[file], all
// from 0, or from no file when file is -1.
type segment struct {
	column, file, line, sourceColumn int
}

// places names the places of stack traces in the files the code came from: sources for the
// bundle a Pool loads, devSources for the modules the dev VMs of tifa dev import.
type places interface {
	// explain returns err with the places of its stack trace named in the sources, see
	// sources.explain.
	explain(err error, loading bool) error
	// appPlace returns the place in the sources of the first frame of stack in code of the app.
	appPlace(stack string) (string, bool)
	// rename returns stack with each place it can name in the sources named there.
	rename(stack string) string
	// first names the first place of frame in the sources.
	first(frame string) (string, bool)
}

// explain returns err with the stack trace of the exception of the bundle it carries, the places
// in it given in the sources, and for a missing require which code called it and what to do.
// loading says that the bundle failed as it loaded, before any render. Errors that carry no stack
// trace come back as they are.
func (s *sources) explain(err error, loading bool) error {
	head, stack, text, ok := explainStack(err, s.rename)
	if !ok {
		return err
	}
	if head == missingRequire {
		if place := bundlePlace.FindString(stack); place != "" {
			line, column := placeOf(place)
			text += "\n" + s.requireAdvice(line, column, loading)
		}
	}
	if strings.HasSuffix(head, nodeModuleUsed) {
		text += "\n" + s.nodeModuleAdvice(stack, loading)
	}
	return &explainedError{err: err, text: text}
}

// explainStack returns the head and the stack trace of the exception err carries, and err's text
// with its frames, at most maxFrames, renamed by rename. ok is false for an error without a stack
// trace.
func explainStack(err error, rename func(string) string) (head, stack, text string, ok bool) {
	var reported *scriptError
	var js *beastjs.Error
	switch {
	case errors.As(err, &reported):
		head, stack, _ = strings.Cut(reported.text, "\n")
	case errors.As(err, &js):
		head, stack = js.Name+": "+js.Message, js.Stack
	}
	if strings.TrimSpace(stack) == "" {
		return "", "", "", false
	}
	frames := strings.Split(strings.TrimRight(stack, "\n"), "\n")
	more := len(frames) - maxFrames
	if more > 0 {
		frames = frames[:maxFrames]
	}
	text = err.Error() + "\n" + rename(strings.Join(frames, "\n"))
	if more > 0 {
		text += fmt.Sprintf("\n    ... %d more frames", more)
	}
	return head, stack, text, true
}

// rename names each place of the bundle in stack by its place in the sources.
func (s *sources) rename(stack string) string {
	return bundlePlace.ReplaceAllStringFunc(stack, func(place string) string {
		line, column := placeOf(place)
		return s.name(line, column)
	})
}

// first names the first place of the bundle in frame by its place in the sources.
func (s *sources) first(frame string) (string, bool) {
	place := bundlePlace.FindString(frame)
	if place == "" {
		return "", false
	}
	line, column := placeOf(place)
	return s.name(line, column), true
}

// placeOf reads the line and column, both from 1, of a match of bundlePlace.
func placeOf(place string) (int, int) {
	m := bundlePlace.FindStringSubmatch(place)
	line, _ := strconv.Atoi(m[1])
	column, _ := strconv.Atoi(m[2])
	return line, column
}

// nodeAdvice is what to do about code that took a path meant for Node, which depends on whether the
// bundle was loading.
func nodeAdvice(loading bool) string {
	if loading {
		return "The bundle runs it as it loads, before any page renders, so moving the call into a useEffect does not help: " +
			"import the package from a .client file, which runs in the browser only, or use a build of it that does not need Node."
	}
	return "Import the package from a .client file, or call it from a useEffect, which run in the browser only, " +
		"or use a build of the package that does not need Node."
}

// nodeModuleAdvice says where the code that used the stand-in of a Node module is, by the first
// frame of stack with a place in the sources: the frames of the stand-in have none. It then says
// why it fails and what to do.
func (s *sources) nodeModuleAdvice(stack string, loading bool) string {
	where := "Code of the bundle used it"
	for _, place := range bundlePlace.FindAllString(stack, maxFrames) {
		line, column := placeOf(place)
		if file, sourceLine, sourceColumn, ok := s.source(line, column); ok {
			where = fmt.Sprintf("The code at %s:%d:%d used it", file, sourceLine+1, sourceColumn+1)
			break
		}
	}
	return where + ". SSR runs in beastjs, which has no Node modules, so this code took a path meant for Node. " + nodeAdvice(loading)
}

// requireAdvice says which code called require at line and column of the bundle, why it fails,
// and what to do, which depends on whether the bundle was loading.
func (s *sources) requireAdvice(line, column int, loading bool) string {
	why := ". SSR runs in beastjs, which has no require, so this code took a path meant for Node. " + nodeAdvice(loading)
	file, sourceLine, sourceColumn, ok := s.source(line, column)
	if !ok {
		call := nodeModule.FindStringSubmatch(s.text(line, column))
		if call != nil {
			return fmt.Sprintf("The bundle loads the Node module %q at %s", call[1], s.name(line, column)) + why
		}
		return fmt.Sprintf("The code at %s calls require", s.name(line, column)) + why
	}
	place := fmt.Sprintf("%s:%d:%d", file, sourceLine+1, sourceColumn+1)
	if name := packageName(file); name != "" {
		return fmt.Sprintf("The package %s calls require at %s", name, place) + why
	}
	return fmt.Sprintf("The code at %s calls require", place) + why
}

// name names line and column of the bundle, both from 1, by its place in the sources, or in
// ssr.js when no source maps to it.
func (s *sources) name(line, column int) string {
	if file, sourceLine, sourceColumn, ok := s.source(line, column); ok {
		return fmt.Sprintf("%s:%d:%d", file, sourceLine+1, sourceColumn+1)
	}
	return fmt.Sprintf("ssr.js:%d:%d", line, column)
}

// source returns the file, line and column, both from 0, that line and column of the bundle,
// both from 1, come from.
func (s *sources) source(line, column int) (string, int, int, bool) {
	_, units, ok := s.locate(line, column)
	if !ok || line > len(s.lines) {
		return "", 0, 0, false
	}
	segments := s.lines[line-1]
	i := sort.Search(len(segments), func(i int) bool { return segments[i].column > units }) - 1
	if i < 0 || segments[i].file < 0 {
		return "", 0, 0, false
	}
	return s.files[segments[i].file], segments[i].line, segments[i].sourceColumn, true
}

// locate returns the offset in the bundle of line and column, both from 1, and the column in
// UTF-16 units from 0. beastjs counts columns in code points, source maps in UTF-16 units.
func (s *sources) locate(line, column int) (offset, units int, ok bool) {
	s.once.Do(s.prepare)
	if line < 1 || line > len(s.starts) || column < 1 {
		return 0, 0, false
	}
	end := len(s.code)
	if line < len(s.starts) {
		end = s.starts[line] - 1
	}
	offset, from := s.starts[line-1], 0
	if marks := s.marks[line-1]; marks != nil {
		k := min((column-1)/markEvery, len(marks)-1)
		offset, units, from = marks[k].offset, marks[k].units, k*markEvery
	}
	for range column - 1 - from {
		if offset >= end {
			return 0, 0, false
		}
		r, size := utf8.DecodeRuneInString(s.code[offset:end])
		offset += size
		units += utf16.RuneLen(r)
	}
	return offset, units, true
}

// text returns the start of line of the bundle from column on, both from 1.
func (s *sources) text(line, column int) string {
	offset, _, ok := s.locate(line, column)
	if !ok {
		return ""
	}
	rest := s.code[offset:]
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	return rest[:min(len(rest), 512)]
}

// prepare indexes the lines of the bundle and decodes the source map.
func (s *sources) prepare() {
	s.starts = []int{0}
	s.marks = map[int][]mark{}
	var marks []mark
	points, units := 0, 0
	for i, r := range s.code {
		if r == '\n' {
			if marks != nil {
				s.marks[len(s.starts)-1] = marks
				marks = nil
			}
			s.starts = append(s.starts, i+1)
			points, units = 0, 0
			continue
		}
		if points > 0 && points%markEvery == 0 {
			if marks == nil {
				marks = []mark{{s.starts[len(s.starts)-1], 0}}
			}
			marks = append(marks, mark{i, units})
		}
		points++
		units += utf16.RuneLen(r)
	}
	if marks != nil {
		s.marks[len(s.starts)-1] = marks
	}
	s.decode()
}

// decode reads the source map. A map it cannot read in full maps nothing, the places stay in
// ssr.js: a wrong place would name the wrong package.
func (s *sources) decode() {
	if s.raw == nil && s.fetch != nil {
		// A map that is not base64 maps nothing.
		if raw, err := base64.StdEncoding.DecodeString(s.fetch()); err == nil {
			s.raw = raw
		}
	}
	if s.raw == nil {
		return
	}
	var m struct {
		Version    float64  `json:"version"` // a JSON number, so 3.0 is 3 too
		SourceRoot string   `json:"sourceRoot"`
		Sources    []string `json:"sources"`
		Names      []string `json:"names"`
		Mappings   string   `json:"mappings"`
	}
	if json.Unmarshal(s.raw, &m) != nil || m.Version != 3 {
		return
	}
	lines, ok := mappings(m.Mappings, len(m.Sources), len(m.Names))
	if !ok {
		return
	}
	s.files = m.Sources
	if m.SourceRoot != "" {
		root := strings.TrimSuffix(m.SourceRoot, "/") + "/"
		s.files = make([]string, len(m.Sources))
		for i, source := range m.Sources {
			s.files[i] = root + source
		}
	}
	s.lines = lines
}

// mappings decodes the mappings of a source map with sources files and names names, by line
// of the bundle. It reports false when any segment is broken or points outside the sources.
func mappings(text string, files, names int) ([][]segment, bool) {
	var lines [][]segment
	file, line, column, name := 0, 0, 0, 0
	for text := range strings.SplitSeq(text, ";") {
		var segments []segment
		generated := 0
		for field := range strings.SplitSeq(text, ",") {
			if field == "" && text == "" {
				continue
			}
			values, ok := vlq(field)
			if !ok {
				return nil, false
			}
			switch len(values) {
			case 1:
				generated += values[0]
				segments = append(segments, segment{column: generated, file: -1})
			case 4, 5:
				generated += values[0]
				file, line, column = file+values[1], line+values[2], column+values[3]
				if len(values) == 5 {
					name += values[4]
					if name < 0 || name >= names {
						return nil, false
					}
				}
				if file < 0 || file >= files || line < 0 || column < 0 {
					return nil, false
				}
				segments = append(segments, segment{generated, file, line, column})
			default:
				return nil, false
			}
			if generated < 0 {
				return nil, false
			}
		}
		lines = append(lines, segments)
	}
	return lines, true
}

// vlq decodes the Base64 VLQ numbers of one source map segment.
func vlq(field string) ([]int, bool) {
	const digits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var values []int
	value, shift := 0, 0
	for i := range len(field) {
		digit := strings.IndexByte(digits, field[i])
		if digit < 0 || shift > 30 {
			return nil, false
		}
		value |= (digit & 31) << shift
		if digit&32 != 0 {
			shift += 5
			continue
		}
		if value&1 != 0 {
			values = append(values, -(value >> 1))
		} else {
			values = append(values, value>>1)
		}
		value, shift = 0, 0
	}
	return values, shift == 0
}

// packageName returns the npm package that file belongs to, by the last node_modules in its
// path, or "" for a file outside node_modules.
func packageName(file string) string {
	parts := strings.Split(file, "/")
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] != "node_modules" {
			continue
		}
		if strings.HasPrefix(parts[i+1], "@") && i+2 < len(parts) {
			return parts[i+1] + "/" + parts[i+2]
		}
		return parts[i+1]
	}
	return ""
}
