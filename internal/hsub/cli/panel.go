package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"hstun/internal/hsub/config"
	"hstun/internal/hsub/web"
)

func cmdPanel(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("panel: set-password|show")
	}
	sub, args := args[0], args[1:]
	fs := newFlagSet("panel " + sub)
	cp := configFlag(fs)
	user := fs.String("user", "admin", "set-password: the admin user name")
	random := fs.Bool("random", false, "set-password: make a random password and print it once")
	pwFile := fs.String("password-file", "", "set-password: read the password from this file (- for stdin)")
	if _, err := parseArgs(fs, args, false); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	switch sub {
	case "set-password":
		var pw string
		switch {
		case *random:
			if pw, err = web.RandomPassword(); err != nil {
				return err
			}
		case *pwFile != "":
			if pw, err = readPassword(*pwFile); err != nil {
				return err
			}
		default:
			if pw, err = promptPassword(out); err != nil {
				return err
			}
		}
		a, err := web.NewAuth(*user, pw, time.Now())
		if err != nil {
			return err
		}
		if err := web.WriteAuth(cfg.Panel.AuthFile, a); err != nil {
			return err
		}
		if *random {
			fmt.Fprintf(out, "user:     %s\npassword: %s\n(shown once: write it down; hsub keeps only a hash)\n", *user, pw)
		} else {
			fmt.Fprintf(out, "the password of %s is set\n", *user)
		}
		if !cfg.Panel.Enabled {
			fmt.Fprintln(out, "the panel is off: hstun-ctl panel web enable")
		}
		return nil
	case "show":
		state := "off (hstun-ctl panel web enable)"
		if cfg.Panel.Enabled {
			state = "on"
		}
		_, aerr := web.ReadAuth(cfg.Panel.AuthFile)
		acct := "set"
		if aerr != nil {
			acct = "not set yet (hstun-ctl panel web set-password --random)"
		}
		scheme := "http"
		if cfg.Panel.TLSCert != "" {
			scheme = "https"
		}
		fmt.Fprintf(out, "panel:    %s\nlisten:   %s\naddress:  %s://%s/%s/\naccount:  %s\n", state, cfg.Panel.Listen, scheme, cfg.Panel.Listen, cfg.Panel.BasePath, acct)
		return nil
	}
	return fmt.Errorf("unknown panel command %q", sub)
}

// readPassword reads one line from a file or stdin (-).
func readPassword(src string) (string, error) {
	var r io.Reader = stdin
	if src != "-" {
		f, err := os.Open(src)
		if err != nil {
			return "", err
		}
		defer f.Close()
		r = f
	}
	line, err := bufio.NewReader(io.LimitReader(r, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// promptPassword asks twice on the terminal without echo (stty), or reads one line when there is no terminal.
func promptPassword(out io.Writer) (string, error) {
	f, ok := stdin.(*os.File)
	if !ok {
		return readPassword("-")
	}
	if st, err := f.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return readPassword("-")
	}
	off := exec.Command("stty", "-echo")
	off.Stdin = f
	if err := off.Run(); err != nil {
		return "", errors.New("cannot turn off the terminal echo (stty): give --password-file - or use --random")
	}
	defer func() {
		on := exec.Command("stty", "echo")
		on.Stdin = f
		_ = on.Run()
		fmt.Fprintln(out)
	}()
	ask := func(q string) (string, error) {
		fmt.Fprint(out, q)
		l, err := bufio.NewReader(f).ReadString('\n')
		return strings.TrimRight(l, "\r\n"), err
	}
	a, err := ask("New password: ")
	if err != nil {
		return "", err
	}
	b, err := ask("\nAgain: ")
	if err != nil {
		return "", err
	}
	if a != b {
		return "", errors.New("the two passwords differ")
	}
	return a, nil
}
