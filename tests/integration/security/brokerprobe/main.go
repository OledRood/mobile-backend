package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"mobile-backend/internal/security"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const endpoint = "amqps://rabbitmq:5671/messenger"

func connect(identity, serverName string, auth amqp.Authentication) (*amqp.Connection, error) {
	cfg, err := security.LoadClientTLS("/fixtures/backend-ca.crt")
	if err != nil {
		log.Fatal(err)
	}
	cfg.ServerName = serverName
	cfg.MaxVersion = tls.VersionTLS12
	if identity != "" {
		cert, err := tls.LoadX509KeyPair("/fixtures/"+identity+".crt", "/fixtures/"+identity+".key")
		if err != nil {
			log.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return amqp.DialConfig(endpoint, amqp.Config{
		SASL: []amqp.Authentication{auth}, TLSClientConfig: cfg, Dial: amqp.DefaultDial(5 * time.Second),
	})
}

func requireDenied(err error, description string) {
	var denied *amqp.Error
	if !errors.As(err, &denied) || denied.Code != 403 {
		log.Fatalf("%s: expected AMQP 403, got %v", description, err)
	}
	fmt.Println("PASS:", description)
}

func verifyRole(identity string) {
	conn, err := connect(identity, "", &amqp.ExternalAuth{})
	if err != nil {
		log.Fatal(err)
	}
	defer conn.CloseDeadline(time.Now().Add(time.Second))
	ch, err := conn.Channel()
	if err != nil {
		log.Fatal(err)
	}
	if identity == "relay" {
		_, _, err := ch.Get("image.jobs", false)
		requireDenied(err, "broker-relay cannot consume worker jobs")
		return
	}
	// The routing key cannot match a queue. An admitted publish still fails this test.
	if err := ch.PublishWithContext(context.Background(), "images", "test.acl-probe", false, false, amqp.Publishing{}); err != nil {
		log.Fatal(err)
	}
	// A synchronous operation on this channel waits for the broker to act on the publish.
	requireDenied(ch.Qos(1, 0, false), "broker-worker cannot publish to the relay exchange")
}

func main() {
	for _, test := range []struct{ identity, serverName, description string }{
		{"", "", "broker requires a client certificate"},
		{"foreign", "", "broker rejects an untrusted client CA"},
		{"relay", "wrong.invalid", "client rejects the broker under a wrong hostname"},
	} {
		conn, err := connect(test.identity, test.serverName, &amqp.ExternalAuth{})
		if err == nil {
			_ = conn.Close()
			log.Fatalf("unexpected broker access: %s", test.description)
		}
		fmt.Println("PASS:", test.description)
	}
	_, err := connect("wrong-san", "", &amqp.ExternalAuth{})
	requireDenied(err, "same-CA client with the expected CN and the wrong SAN cannot authenticate")
	conn, err := connect("worker", "", &amqp.PlainAuth{Username: "broker-relay", Password: "synthetic"})
	if err == nil {
		_ = conn.Close()
		log.Fatal("broker allowed PLAIN")
	}
	if !errors.Is(err, amqp.ErrSASL) {
		log.Fatalf("expected EXTERNAL to be the only mechanism, got %v", err)
	}
	fmt.Println("PASS: PLAIN cannot override the broker certificate identity")
	verifyRole("relay")
	verifyRole("worker")
}
