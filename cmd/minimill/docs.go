package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/Yud/minimill/shipped/docs"
)

// docsCmd prints a guide built into the binary, or one of its files. It
// needs no daemon, so a coding agent outside Minimill can read it too.
func docsCmd(args []string, out io.Writer) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("usage: minimill docs <topic> [file]: the topics are %s", strings.Join(docs.Topics(), ", "))
	}
	file := ""
	if len(args) == 2 {
		file = args[1]
	}
	b, err := docs.Read(args[0], file)
	if err != nil {
		return err
	}
	_, err = out.Write(b)
	return err
}
