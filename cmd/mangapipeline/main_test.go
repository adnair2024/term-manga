package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/adnair2024/term-manga/internal/version"
)

func TestParseFlags(t *testing.T) {
	cases := []struct {
		args     []string
		code     int
		done     bool
		out, err string
	}{
		{nil, 0, false, "", ""},
		{[]string{"-version"}, 0, true, "mangapipeline " + version.Version, ""},
		{[]string{"--version"}, 0, true, "mangapipeline " + version.Version, ""},
		{[]string{"-h"}, 0, true, "", "MANGA_DIR"},
		{[]string{"-nope"}, 2, true, "", "not defined"},
		{[]string{"one piece"}, 2, true, "", "unexpected argument"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		code, done := parseFlags(c.args, &out, &errb)
		if code != c.code || done != c.done {
			t.Errorf("%v: code %d done %v, want %d %v", c.args, code, done, c.code, c.done)
		}
		if !strings.Contains(out.String(), c.out) || !strings.Contains(errb.String(), c.err) {
			t.Errorf("%v: stdout %q stderr %q, want %q and %q", c.args, out.String(), errb.String(), c.out, c.err)
		}
	}
}
