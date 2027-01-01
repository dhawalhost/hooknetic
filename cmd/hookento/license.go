package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/internal/license"
)

const licenseUsage = `hookento license keys  -private FILE
    Make the key pair that signs licences. Do this once. The private key goes to FILE and the public key is printed.
hookento license issue -private FILE -customer "Acme" -days 365
    Make a customer's licence key`

// licenses is run by the vendor, never on a customer's server.
func licenses(args []string) error {
	if len(args) < 1 {
		return errors.New("usage:\n" + licenseUsage)
	}
	switch args[0] {
	case "keys":
		f := flag.NewFlagSet("keys", flag.ExitOnError)
		file := f.String("private", "", "new file for the private key")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *file == "" {
			return errors.New("set -private to a new file outside this repository")
		}
		pub, priv, err := license.NewKeys()
		if err != nil {
			return err
		}
		// Never replaces a file: losing the old key would mean reissuing every licence.
		out, err := os.OpenFile(*file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := out.WriteString(priv + "\n"); err != nil {
			return errors.Join(err, out.Close())
		}
		if err := out.Close(); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Private key saved to %s. Keep it secret and backed up: whoever has it can make licences.\nPut this public key in internal/license/public.key:\n", *file)
		fmt.Println(pub)
		return nil
	case "issue":
		f := flag.NewFlagSet("issue", flag.ExitOnError)
		file := f.String("private", "", "file with the private key")
		customer := f.String("customer", "", "who the licence is for")
		days := f.Int("days", 365, "how long it lasts")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *file == "" || *customer == "" || *days < 1 {
			return errors.New("set -private, -customer and a positive -days")
		}
		priv, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		key, err := license.Issue(strings.TrimSpace(string(priv)), *customer, time.Now().AddDate(0, 0, *days))
		if err != nil {
			return err
		}
		fmt.Println(key)
		return nil
	}
	return errors.New("usage:\n" + licenseUsage)
}
