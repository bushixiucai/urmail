package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
)

func runPluginCatalogCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl plugin catalog <sign|verify> [OPTIONS]")
	}
	switch args[0] {
	case "sign":
		return runPluginCatalogSign(args[1:], out)
	case "verify":
		return runPluginCatalogVerify(args[1:], out)
	default:
		return fmt.Errorf("unknown plugin catalog subcommand %q (expected sign or verify)", args[0])
	}
}

func runPluginCatalogSign(args []string, out io.Writer) error {
	fsFlags := flag.NewFlagSet("plugin catalog sign", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	indexFlag := fsFlags.String("index", "", "path to catalog index JSON file")
	keyFlag := fsFlags.String("key", "", "Ed25519 private key (base64 string or path to key file)")
	outFlag := fsFlags.String("out", "", "output signature file path (defaults to <index>.sig)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	indexPath := strings.TrimSpace(*indexFlag)
	keyInput := strings.TrimSpace(*keyFlag)
	if indexPath == "" || keyInput == "" {
		return fmt.Errorf("usage: urmailctl plugin catalog sign --index <file> --key <privkey-b64> [--out <sigfile>]")
	}

	//nolint:gosec // indexPath is an operator-provided CLI argument
	rawIndex, err := os.ReadFile(indexPath)
	if err != nil {
		return fmt.Errorf("read index file: %w", err)
	}
	privKey, err := loadEd25519PrivateKey(keyInput)
	if err != nil {
		return err
	}
	sigB64, err := catalog.SignIndex(rawIndex, privKey)
	if err != nil {
		return err
	}

	sigPath := strings.TrimSpace(*outFlag)
	if sigPath == "" {
		sigPath = indexPath + ".sig"
	}
	if err := writeFileAtomicSimple(sigPath, []byte(sigB64+"\n"), 0o644); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "signed catalog index %s -> %s\n", indexPath, sigPath)
	return nil
}

func runPluginCatalogVerify(args []string, out io.Writer) error {
	fsFlags := flag.NewFlagSet("plugin catalog verify", flag.ContinueOnError)
	fsFlags.SetOutput(io.Discard)
	indexFlag := fsFlags.String("index", "", "path to catalog index JSON file")
	sigFlag := fsFlags.String("sig", "", "path to .sig signature file")
	pubkeyFlag := fsFlags.String("pubkey", "", "base64-encoded Ed25519 public key")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	indexPath := strings.TrimSpace(*indexFlag)
	sigPath := strings.TrimSpace(*sigFlag)
	pubKey := strings.TrimSpace(*pubkeyFlag)
	if indexPath == "" || sigPath == "" || pubKey == "" {
		return fmt.Errorf("usage: urmailctl plugin catalog verify --index <file> --sig <sigfile> --pubkey <pub-b64>")
	}

	//nolint:gosec // indexPath is an operator-provided CLI argument
	rawIndex, err := os.ReadFile(indexPath)
	if err != nil {
		return fmt.Errorf("read index file: %w", err)
	}
	//nolint:gosec // sigPath is an operator-provided CLI argument
	rawSig, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("read signature file: %w", err)
	}
	if strings.TrimSpace(string(rawSig)) == "" {
		return errors.New("signature file is empty")
	}
	if err := catalog.VerifyIndex(rawIndex, string(rawSig), pubKey); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "signature valid")
	return nil
}
