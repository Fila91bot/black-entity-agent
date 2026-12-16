// Komanda aicoder je ulazna točka CLI alata.
package main

import (
	"os"

	"aicoder/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}
