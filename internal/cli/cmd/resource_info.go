package cmd

import (
	"fmt"
	"io"
	"strings"

	"rmbl/internal/pack"
)

// printResourceInfo writes the human-readable view of a pack or job with its
// version history.
func printResourceInfo(w io.Writer, d *pack.PackDetail) {
	printResourceFields(w, d)
	fmt.Fprintf(w, "Versions:    %d\n", len(d.Versions))
	fmt.Fprintln(w)

	if len(d.Versions) > 0 {
		fmt.Fprintln(w, "Version History:")
		for _, v := range d.Versions {
			fmt.Fprintf(w, "  - %s\n", pack.Printable(v.Version))
		}
	}
}

// printResourceFields writes everything but the versions. Every
// server-supplied string goes through pack.Printable.
func printResourceFields(w io.Writer, d *pack.PackDetail) {
	orNone := func(s string) string {
		if s == "" {
			return "-"
		}
		return pack.Printable(s)
	}
	tags := make([]string, len(d.Tags))
	for i, t := range d.Tags {
		tags[i] = pack.Printable(t)
	}

	fmt.Fprintf(w, "Name:        %s\n", pack.Printable(d.Name))
	if d.Namespace != "" {
		fmt.Fprintf(w, "Namespace:   %s\n", pack.Printable(d.Namespace))
	}
	if d.ID != 0 {
		fmt.Fprintf(w, "ID:          %d\n", d.ID)
	}
	fmt.Fprintf(w, "Description: %s\n", orNone(d.Description))
	fmt.Fprintf(w, "License:     %s\n", orNone(d.License))
	fmt.Fprintf(w, "Repository:  %s\n", orNone(d.RepositoryURL))
	fmt.Fprintf(w, "File path:   %s\n", orNone(d.FilePath))
	fmt.Fprintf(w, "Tags:        %s\n", orNone(strings.Join(tags, ", ")))
}
