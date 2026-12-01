package main

import (
	"os"
	"time"

	"github.com/georgebuilds/knopher/internal/cli"
)

var exitFunc = os.Exit

func main() {
	wd, _ := os.Getwd()
	code := cli.Run(os.Args, cli.Env{
		In:     os.Stdin,
		Out:    os.Stdout,
		Err:    os.Stderr,
		Now:    time.Now,
		Getenv: os.Getenv,
		Wd:     wd,
	})
	exitFunc(code)
}
