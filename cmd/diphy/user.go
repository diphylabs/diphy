// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
)

// runUser manages who may sign in: diphy user set|remove|list. It works on the
// Labs database directly, so it runs on the station (docker compose exec labs ...).
func runUser(ctx context.Context, args []string) error {
	usage := errors.New("usage: diphy user set NAME | diphy user remove NAME | diphy user list")
	if len(args) == 0 {
		return usage
	}
	gdb, err := db.Open(ctx, config.Load().DatabaseURL)
	if err != nil {
		return err
	}
	if err := auth.Migrate(gdb); err != nil {
		return err
	}
	users := &auth.Store{DB: gdb}
	switch {
	case args[0] == "list" && len(args) == 1:
		list, err := users.Users()
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("No users yet: add one with diphy user set NAME.")
		}
		for _, u := range list {
			fmt.Printf("%-24s added %s\n", u.Name, u.CreatedAt.Format("2006-01-02"))
		}
		return nil
	case args[0] == "set" && len(args) == 2:
		name := args[1]
		if err := auth.CheckName(name); err != nil {
			return err
		}
		pw, err := readPassword()
		if err != nil {
			return err
		}
		created, err := users.SetPassword(name, pw)
		if err != nil {
			return err
		}
		if created {
			fmt.Printf("Added %s.\n", auth.NormalName(name))
		} else {
			fmt.Printf("Changed the password of %s, and signed them out everywhere.\n", auth.NormalName(name))
		}
		return nil
	case args[0] == "remove" && len(args) == 2:
		if err := users.Remove(args[1]); err != nil {
			return err
		}
		fmt.Printf("Removed %s.\n", auth.NormalName(args[1]))
		return nil
	}
	return usage
}

// readPassword reads the new password: asked twice, unseen, on a terminal; one
// line from the input otherwise (setup.sh pipes it in).
func readPassword() (string, error) {
	in := bufio.NewReader(os.Stdin)
	if st, err := os.Stdin.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no password on the input")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	ask := func(prompt string) (string, error) {
		fmt.Print(prompt)
		echo(false)
		defer func() { echo(true); fmt.Println() }()
		line, err := in.ReadString('\n')
		return strings.TrimRight(line, "\r\n"), err
	}
	pw, err := ask("Password: ")
	if err != nil {
		return "", err
	}
	if err := auth.CheckPassword(pw); err != nil {
		return "", err
	}
	again, err := ask("Again: ")
	if err != nil {
		return "", err
	}
	if again != pw {
		return "", errors.New("the two passwords differ")
	}
	return pw, nil
}

func echo(on bool) {
	arg := "-echo"
	if on {
		arg = "echo"
	}
	cmd := exec.Command("stty", arg)
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
}
