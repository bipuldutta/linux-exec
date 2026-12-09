package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log"
	"os"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

var (
	// In a real system, this would likely be backed by a database or external service.
	// For this assignment, we are hardcoding it here.
	authorizedClients = map[string]bool{
		"trusted-client": true,
	}
)

func getClientCN(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "unknown"
	}
	tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tlsInfo.State.PeerCertificates) == 0 {
		return "unknown"
	}
	return tlsInfo.State.PeerCertificates[0].Subject.CommonName
}

func getTLSConfig(caCertPath, certPath, keyPath string) (*tls.Config, error) {
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		log.Fatal(err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		log.Fatal("failed to load CA")
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		log.Fatal(err)
	}

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert, // <-- magic to enforce mTLS
		MinVersion:   tls.VersionTLS13,
	}
	return tlsCfg, nil
}

// AuthenticateAndAuthorize examines client certificates and extracts CN to authorize the client.
// If the CN is not in the authorized client list, it returns an error which will be sent back to the client.
func authenticateAndAuthorize(ctx context.Context) (context.Context, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "no peer found on connection")
	}

	tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "connection is not TLS")
	}

	if len(tlsInfo.State.PeerCertificates) == 0 {
		return nil, status.Error(codes.Unauthenticated, "client certificate is required")
	}

	// Examine the CN from the client certificate for authorization
	clientCert := tlsInfo.State.PeerCertificates[0]
	cn := clientCert.Subject.CommonName
	if !authorizedClients[cn] {
		return nil, status.Errorf(codes.PermissionDenied, "unauthorized client CN: %s", cn)
	}

	return ctx, nil
}
