package accesssignals

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// A connection that has not opened by then is refused, and the consumer tries again.
	connectWithin = 5 * time.Second
	// A broker that stops answering is noticed within two of these, and the connection is
	// lost; every call on an open connection is bounded by it.
	heartbeatEvery = 10 * time.Second
	closeWithin    = 2 * time.Second
	// Signals are taken this many at a time before their acknowledgements.
	prefetch = 32
)

// RabbitMQ is the broker the monolith sends its signals to, on a fanout exchange.
type RabbitMQ struct {
	url      string
	exchange string
}

func NewRabbitMQ(url, exchange string) *RabbitMQ {
	return &RabbitMQ{url: url, exchange: exchange}
}

// Subscribe connects, declares the exchange as the monolith does, a queue of this
// instance's own that the broker deletes when the connection ends, binds it and reads it.
func (r *RabbitMQ) Subscribe(ctx context.Context) (Subscription, error) {
	stopInterrupting := func() bool { return false }
	defer func() { stopInterrupting() }()
	connection, err := amqp.DialConfig(r.url, amqp.Config{
		Heartbeat: heartbeatEvery,
		Locale:    "en_US",
		Dial: func(network, address string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: connectWithin}
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			// Bounds the handshakes; the client clears it once the connection is open, and
			// heartbeats bound it from then on. Meet stopping ends them at once.
			if err := conn.SetDeadline(time.Now().Add(connectWithin)); err != nil {
				return nil, errors.Join(err, conn.Close())
			}
			stopInterrupting = context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
			return conn, nil
		},
	})
	if err != nil {
		// The client's errors name the address and never the credentials.
		return nil, fmt.Errorf("connect to RabbitMQ: %w", err)
	}
	deliveries, err := r.readOwnQueue(connection)
	if err != nil {
		return nil, errors.Join(err, connection.CloseDeadline(time.Now().Add(closeWithin)))
	}
	return &rabbitMQSubscription{connection: connection, deliveries: deliveries}, nil
}

func (r *RabbitMQ) readOwnQueue(connection *amqp.Connection) (<-chan amqp.Delivery, error) {
	channel, err := connection.Channel()
	if err != nil {
		return nil, fmt.Errorf("open a channel: %w", err)
	}
	const noWait = false
	var noArguments amqp.Table
	const durableExchange, autoDeletedExchange, internalExchange = true, false, false
	if err := channel.ExchangeDeclare(r.exchange, amqp.ExchangeFanout, durableExchange, autoDeletedExchange, internalExchange, noWait, noArguments); err != nil {
		return nil, fmt.Errorf("declare the exchange %s: %w", r.exchange, err)
	}
	const serverNamed, durableQueue, autoDeletedQueue, exclusiveQueue = "", false, true, true
	queue, err := channel.QueueDeclare(serverNamed, durableQueue, autoDeletedQueue, exclusiveQueue, noWait, noArguments)
	if err != nil {
		return nil, fmt.Errorf("declare a queue of this instance: %w", err)
	}
	const everyRoutingKey = ""
	if err := channel.QueueBind(queue.Name, everyRoutingKey, r.exchange, noWait, noArguments); err != nil {
		return nil, fmt.Errorf("bind the queue to %s: %w", r.exchange, err)
	}
	const noSizeLimit, forThisChannel = 0, false
	if err := channel.Qos(prefetch, noSizeLimit, forThisChannel); err != nil {
		return nil, fmt.Errorf("set the prefetch: %w", err)
	}
	const consumerNamed, autoAck, exclusiveConsumer, noLocal = "", false, true, false
	deliveries, err := channel.Consume(queue.Name, consumerNamed, autoAck, exclusiveConsumer, noLocal, noWait, noArguments)
	if err != nil {
		return nil, fmt.Errorf("read the queue: %w", err)
	}
	return deliveries, nil
}

type rabbitMQSubscription struct {
	connection *amqp.Connection
	deliveries <-chan amqp.Delivery
	// acknowledger is the channel the deliveries came on, known from the first of them.
	acknowledger amqp.Acknowledger
}

func (s *rabbitMQSubscription) Next(ctx context.Context) (Delivery, bool) {
	select {
	case <-ctx.Done():
		return Delivery{}, false
	case delivery, isOpen := <-s.deliveries:
		if !isOpen {
			return Delivery{}, false
		}
		s.acknowledger = delivery.Acknowledger
		// The monolith names a signal in the "type" header (Symfony's InteropSerializer);
		// a header missing or of another type leaves it unnamed, and it is not read.
		signalType, _ := delivery.Headers["type"].(string)
		return Delivery{Tag: delivery.DeliveryTag, Type: signalType, Body: delivery.Body}, true
	}
}

func (s *rabbitMQSubscription) Ack(tag uint64) error {
	if s.acknowledger == nil {
		return errors.New("acknowledge a signal before any was delivered")
	}
	const multiple = false
	return s.acknowledger.Ack(tag, multiple)
}

func (s *rabbitMQSubscription) Close() error {
	if s.connection.IsClosed() {
		return nil
	}
	return s.connection.CloseDeadline(time.Now().Add(closeWithin))
}
