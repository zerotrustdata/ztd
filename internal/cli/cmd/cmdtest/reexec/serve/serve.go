// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package serve contains the listener-capable re-exec mode used only by
// integration tests.
package serve

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// IfRequested starts the minimal HTTPS health server when an integration test
// binary is re-executed as a Gateway child in serve mode.
func IfRequested() {
	if len(os.Args) <= 1 || os.Args[1] != "gw" || os.Getenv(string(constants.EnvVar.TestReexec)) != "serve" {
		return
	}
	port := parseHTTPSPortFromArgs(os.Args)
	if port == 0 {
		os.Exit(0)
	}
	tlsCert, bundlePEM, err := generateReexecCertificate()
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "re-exec health server cert: %v\n", err)
		os.Exit(1)
	}
	if pkiDir := parseStringFlagFromArgs(os.Args, "--pki-dir"); pkiDir != "" {
		if err := writeReexecTrustBundle(pkiDir, bundlePEM); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "re-exec health server bundle: %v\n", err)
			os.Exit(1)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "re-exec health server: %v\n", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(constants.APIPaths.Health, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"status":"ok","mode":"gateway","posture":"doctrine","pid":%d}`, os.Getpid())
	})
	mux.HandleFunc(constants.APIPaths.WellKnownPKICABundle, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bundlePEM)
	})
	tlsConfig := &tls.Config{
		Certificates:     []tls.Certificate{tlsCert},
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.Serve(tls.NewListener(ln, tlsConfig)); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "re-exec health server: %v\n", err)
		os.Exit(1)
	}
}

func generateReexecCertificate() (tls.Certificate, []byte, error) {
	caKey, err := pqcrypto.GenerateKey()
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ztd Re-Exec Root CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caKey.PublicKey(), caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	leafKey, err := pqcrypto.GenerateKey()
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: "localhost"},
		DNSNames:           []string{"localhost"},
		IPAddresses:        []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:          now.Add(-time.Minute),
		NotAfter:           now.Add(time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.MLDSA65,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, leafKey.PublicKey(), caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	bundlePEM := append(append([]byte{}, caPEM...), leafPEM...)
	return tls.Certificate{
		Certificate: [][]byte{leafDER, caDER},
		PrivateKey:  leafKey,
	}, bundlePEM, nil
}

// writeReexecTrustBundle writes the bundle where the parent's health check
// reads it: <pkiDir>/trust/ztdg-ca-bundle.pem. pkiDir is <base>/.ztd/pki, and
// RuntimeFileService takes <base> and appends .ztd itself.
func writeReexecTrustBundle(pkiDir string, bundlePEM []byte) error {
	fileSvc, err := fs.NewRuntimeFileService(filepath.Dir(filepath.Dir(pkiDir)), slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	rel, err := fileSvc.RelFromAbs(filepath.Join(pkiDir, constants.PkiSubdirTrust, constants.PkiFileGatewayBundle))
	if err != nil {
		return err
	}
	return fileSvc.WriteFile(context.Background(), rel, bundlePEM, constants.PermFilePublic)
}

func parseHTTPSPortFromArgs(args []string) int {
	raw := parseStringFlagFromArgs(args, "--https-port")
	if raw == "" {
		return 0
	}
	port, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return port
}

func parseStringFlagFromArgs(args []string, flagName string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flagName {
			return args[i+1]
		}
	}
	return ""
}
