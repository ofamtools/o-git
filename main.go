// Command o-git inspects git repositories, changes, commits, branches, and
// comparisons, built on Ochazuke v2 and Oden v2.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"ofam.dev/oden"
)

func main() {
	app := buildApp(os.Args[1:])
	if err := app.Run(context.Background()); err != nil {
		var ee *oden.ExitError
		if errors.As(err, &ee) {
			if ee.Err != nil {
				fmt.Fprintln(os.Stderr, ee.Err)
			}
			os.Exit(ee.Code)
		}
		fmt.Fprintln(os.Stderr, "o-git:", err)
		os.Exit(1)
	}
}
