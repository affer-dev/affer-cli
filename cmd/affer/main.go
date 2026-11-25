// Command affer is the thin binary entrypoint.
package main

import "os"

func main() {
	os.Exit(cliMain(os.Args[1:]))
}
