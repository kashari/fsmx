package fsm

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

var classRe = regexp.MustCompile(`(?m)^[ \t]*(?:(?:public|protected|private|final|abstract|static|open|data|internal|sealed|non-sealed)\s+)*(?:class|record)\s+(\w+)|@JsonTypeName\(\s*"([^"]+)"`)

// IndexSource maps Java and Kotlin class names, and @JsonTypeName values, to file:line.
func IndexSource(dir string) (map[string]string, error) {
	idx := map[string]string{}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "target", "build", ".gradle", ".idea":
				return filepath.SkipDir
			}
			return nil
		}
		if e := filepath.Ext(p); e != ".java" && e != ".kt" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		IndexFile(idx, p, b)
		return nil
	})
	return idx, err
}

// IndexFile adds the classes declared in one Java or Kotlin file to idx; the first declaration wins.
func IndexFile(idx map[string]string, path string, b []byte) {
	for _, x := range classRe.FindAllSubmatchIndex(b, -1) {
		g := 2
		if x[2] < 0 {
			g = 4
		}
		name := string(b[x[g]:x[g+1]])
		if idx[name] == "" {
			idx[name] = path + ":" + strconv.Itoa(1+bytes.Count(b[:x[g]], []byte("\n")))
		}
	}
}

// Attach fills in the source location of every action whose class was found.
func (m *Machine) Attach(idx map[string]string) {
	set := func(as []Action) {
		for i := range as {
			as[i].Src = idx[as[i].Name]
		}
	}
	for _, s := range m.States {
		set(s.Entry)
		set(s.Exit)
	}
	for _, t := range m.Transitions {
		set(t.Acts)
	}
}
