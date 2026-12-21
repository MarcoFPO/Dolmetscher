package main

import "testing"

func TestCutPoint(t *testing.T) {
	cases := []struct {
		in    string
		limit int
		whole bool
		want  string
	}{
		{"Я потратила на рестораны конкретно", -1, true, "Я потратила на рестораны "},
		{"你回消息很慢呀，是吧我知道", -1, true, "你回消息很慢呀，"},
		{"是不呀我知道他一直水呀会升高", -1, true, "是不呀我知道他一直水呀会升高"},
		{"是不呀我知道他一直水呀会升高", -1, false, ""},
		{"Wort", -1, true, ""},
		{"abc def、ghi", -1, false, "abc def、"},
	}
	for _, c := range cases {
		lim := c.limit
		if lim < 0 {
			lim = len(c.in)
		}
		if got := c.in[:cutPoint(c.in, lim, c.whole)]; got != c.want {
			t.Errorf("cutPoint(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	s := "Привет мир"
	if got := s[:byteOffset(s, 6)]; got != "Привет" {
		t.Errorf("byteOffset = %q", got)
	}
}
