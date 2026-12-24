package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// ui writes human output. Color is used only on a terminal and never when
// NO_COLOR is set.
type ui struct {
	out   io.Writer
	err   io.Writer
	color bool
}

func newUI() *ui {
	color := os.Getenv("NO_COLOR") == "" && isTerminal(os.Stdout)
	return &ui{out: os.Stdout, err: os.Stderr, color: color}
}

func (u *ui) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *ui) bold(s string) string   { return u.paint("1", s) }
func (u *ui) dim(s string) string    { return u.paint("2", s) }
func (u *ui) green(s string) string  { return u.paint("32", s) }
func (u *ui) red(s string) string    { return u.paint("31", s) }
func (u *ui) yellow(s string) string { return u.paint("33", s) }
func (u *ui) cyan(s string) string   { return u.paint("36", s) }

func (u *ui) printf(format string, args ...any) {
	fmt.Fprintf(u.out, format, args...)
}

func (u *ui) println(args ...any) {
	fmt.Fprintln(u.out, args...)
}

func formatMetric(v any) string {
	switch n := v.(type) {
	case float64:
		if n == float64(int64(n)) {
			return fmt.Sprintf("%d", int64(n))
		}
		return fmt.Sprintf("%.2f", n)
	default:
		return fmt.Sprint(v)
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// printEvaluation shows the server's verdict on each step.
func (u *ui) printEvaluation(resp *RunResponse) {
	u.println()
	u.println(u.bold("Results"))
	for _, step := range resp.Steps {
		switch step.Status {
		case "passed":
			u.printf("  %s %s\n", u.green("✓"), step.Name)
		case "failed":
			u.printf("  %s %s\n", u.red("✗"), u.bold(step.Name))
			for _, f := range step.Failures {
				u.printf("      %s\n", f)
			}
			if step.Hint != "" {
				u.printf("      %s %s\n", u.yellow("hint:"), wrap(step.Hint, 66, "            "))
			}
		default:
			u.printf("  %s %s\n", u.dim("-"), u.dim(step.Name+" (skipped)"))
		}
	}

	if len(resp.Metrics) > 0 {
		u.println()
		u.println(u.bold("Measured"))
		for _, k := range sortedKeys(resp.Metrics) {
			u.printf("  %-22s %s\n", k, formatMetric(resp.Metrics[k]))
		}
	}
}

// wrap breaks text at word boundaries, indenting continuation lines.
func wrap(text string, width int, indent string) string {
	words := strings.Fields(text)
	var b strings.Builder
	line := 0
	for i, w := range words {
		if i > 0 {
			if line+1+len(w) > width {
				b.WriteString("\n" + indent)
				line = 0
			} else {
				b.WriteByte(' ')
				line++
			}
		}
		b.WriteString(w)
		line += len(w)
	}
	return b.String()
}
