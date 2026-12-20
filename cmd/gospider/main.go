// Command gospider is GoSpider 2026: a fast, lightweight web crawler and
// reconnaissance tool written in Go.
package main

import "os"

func main() {
	os.Exit(Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
