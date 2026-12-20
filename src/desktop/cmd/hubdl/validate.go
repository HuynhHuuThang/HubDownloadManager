// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"os"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

// runValidate checks a list offline and prints every problem. Exit code 1 means the list
// has errors and would be rejected; warnings alone still exit 0.
func runValidate(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: hubdl validate <list.json>")
		return 2
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "hubdl validate: %v\n", err)
		return 1
	}
	list, problems := listformat.Parse(data)
	errorCount := 0
	for _, p := range problems {
		fmt.Fprintln(stdout, p)
		if p.Severity == listformat.Error {
			errorCount++
		}
	}
	counts := plural(errorCount, "error") + ", " + plural(len(problems)-errorCount, "warning")
	if list == nil {
		fmt.Fprintf(stdout, "FAILED: %s\n", counts)
		return 1
	}
	fmt.Fprintf(stdout, "OK: %s, %s\n", plural(len(list.Items), "item"), counts)
	return 0
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
