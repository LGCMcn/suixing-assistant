package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func loopbackHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback()
	}
	addr, err := netip.ParseAddrPort(host)
	return err == nil && addr.Addr().IsLoopback()
}

func localIP(addr netip.Addr) bool {
	return addr.Zone() == "" && (addr.Unmap().IsPrivate() || addr.Unmap().IsLoopback())
}

// Never derive the console's origin from forwarded headers or arbitrary DNS.
// NAT can remap the external port. Require the browser to echo it exactly.
func consoleRequest(r *http.Request) bool {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if r.TLS == nil || err != nil || !localIP(remote.Addr()) {
		return false
	}
	if ip, err := netip.ParseAddr(r.Host); err == nil {
		return localIP(ip)
	}
	dest, err := netip.ParseAddrPort(r.Host)
	return err == nil && dest.Port() > 0 && localIP(dest.Addr())
}

func newConsolePEM() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	t := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "SuiXing LAN"},
		NotBefore: t.Add(-10 * time.Minute), NotAfter: t.AddDate(3, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, item := range addrs {
			if ip, ok := item.(*net.IPNet); ok && ip.IP.IsPrivate() {
				template.IPAddresses = append(template.IPAddresses, ip.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	defer clear(rawKey)
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey})...), nil
}

// Keep the certificate and key in a single owner-only file. Never replace a
// damaged key silently. Users verify this fingerprint outside the connection.
func consoleCertificate(dir string) (tls.Certificate, string, error) {
	path := filepath.Join(dir, "console.pem")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		raw, err := newConsolePEM()
		if err != nil {
			return tls.Certificate{}, "", err
		}
		defer clear(raw)
		if err = writeNew(path, raw); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return tls.Certificate{}, "", errors.New("请检查 console.pem")
	}
	cert, err := tls.LoadX509KeyPair(path, path)
	if err != nil {
		return tls.Certificate{}, "", errors.New("内网证书读取失败，请检查 console.pem")
	}
	fingerprint := fmt.Sprintf("%X", sha256.Sum256(cert.Certificate[0]))
	if err := privateReplace(dir, "console.sha256", []byte(fingerprint+"\n")); err != nil {
		return tls.Certificate{}, "", err
	}
	return cert, fingerprint, nil
}

func (a *app) startConsole(address string) error {
	host, port, err := net.SplitHostPort(address)
	ip, e := netip.ParseAddr(host)
	num, pErr := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || (!ip.IsUnspecified() && !localIP(ip)) || num == 0 || pErr != nil {
		return errors.New("SUI_CONSOLE_ADDR 请填写本机或内网 IP 和端口")
	}
	cert, fp, err := consoleCertificate(filepath.Dir(a.setupFile))
	if err != nil {
		return err
	}
	network := "tcp4"
	if ip.Is6() {
		network = "tcp6"
	}
	ln, err := net.Listen(network, address)
	if err != nil {
		return err
	}
	server := appServer(a.siteHandler(true))
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	log.Printf("内网 HTTPS 管理入口 %s ，证书 SHA-256 %s", address, fp)
	go func() {
		if err := server.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	return nil
}

func appServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
}
