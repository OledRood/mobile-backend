package broker

import (
	"context"
	"crypto/tls"
	"errors"
	"mobile-backend/internal/security"
	"net"
	"net/url"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	Exchange = "images"
	Queue    = "image.jobs"
	Route    = "process"
)

type boundedConn struct{ net.Conn }

func (c boundedConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// Connect opens a fresh channel to the topology provisioned on the broker.
func Connect(address, caFile, certFile, keyFile string) (*amqp.Connection, *amqp.Channel, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != "amqps" || endpoint.Hostname() == "" || endpoint.User != nil {
		return nil, nil, errors.New("RabbitMQ connection requires an amqps URL without credentials")
	}
	tlsConfig, err := security.LoadClientTLS(caFile)
	if err != nil {
		return nil, nil, err
	}
	identity, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, nil, errors.New("RabbitMQ client identity unavailable")
	}
	tlsConfig.Certificates = []tls.Certificate{identity}
	dial := amqp.DefaultDial(5 * time.Second)
	conn, err := amqp.DialConfig(address, amqp.Config{
		SASL:      []amqp.Authentication{&amqp.ExternalAuth{}},
		Heartbeat: 10 * time.Second, Locale: "en_US",
		TLSClientConfig: tlsConfig,
		Dial: func(network, addr string) (net.Conn, error) {
			c, err := dial(network, addr)
			if err != nil {
				return nil, err
			}
			return boundedConn{c}, nil
		},
	})
	if err != nil {
		// Connection errors may include credentials in a URL.
		return nil, nil, errors.New("RabbitMQ connection unavailable")
	}
	ch, err := conn.Channel()
	if err != nil {
		Close(conn)
		return nil, nil, err
	}
	return conn, ch, nil
}

func Close(conn *amqp.Connection) {
	_ = conn.CloseDeadline(time.Now().Add(time.Second))
}

// Publisher has exactly one in-flight publish. A failed/ambiguous publish
// invalidates its channel before the next event can be attempted.
type Publisher struct {
	ch       *amqp.Channel
	returns  <-chan amqp.Return
	confirms <-chan amqp.Confirmation
}

func NewPublisher(ch *amqp.Channel) (*Publisher, error) {
	if err := ch.Confirm(false); err != nil {
		return nil, err
	}
	return &Publisher{
		ch: ch, returns: ch.NotifyReturn(make(chan amqp.Return, 1)),
		confirms: ch.NotifyPublish(make(chan amqp.Confirmation, 1)),
	}, nil
}

func (p *Publisher) Publish(ctx context.Context, id string, payload []byte) error {
	seq := p.ch.GetNextPublishSeqNo()
	if err := p.ch.PublishWithContext(ctx, Exchange, Route, true, false, amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: id, Body: payload,
	}); err != nil {
		return err
	}
	select {
	case <-p.returns:
		return errors.New("outbox message was not routed")
	case confirm, ok := <-p.confirms:
		if !ok || confirm.DeliveryTag != seq || !confirm.Ack {
			return errors.New("outbox publish was not confirmed")
		}
		// RabbitMQ sends basic.return before its confirm for an unrouted
		// mandatory publish. The client's frame reader enqueues both in order.
		// With a single in-flight message any queued return is for this ID.
		select {
		case <-p.returns:
			return errors.New("outbox message was not routed")
		default:
			return nil
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}
