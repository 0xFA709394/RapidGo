package mq

import (
	"testing"

	"github.com/rapidgo/rapidgo/config"
)

func TestKafkaSecurity(t *testing.T) {
	tlsConfig, mechanism, err := kafkaSecurity(config.KafkaConfig{
		TLS:  config.KafkaTLS{Enabled: true, MinVersion: "1.3", InsecureSkipVerify: true},
		SASL: config.KafkaSASL{Mechanism: "plain", Username: "u", Password: "p"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tlsConfig == nil || tlsConfig.MinVersion == 0 || mechanism == nil || mechanism.Name() != "PLAIN" {
		t.Fatalf("tls=%+v mechanism=%v", tlsConfig, mechanism)
	}
	if _, _, err := kafkaSecurity(config.KafkaConfig{TLS: config.KafkaTLS{Enabled: true, CAFile: "/missing/ca.pem"}}); err == nil {
		t.Fatal("missing CA should fail")
	}
	if _, _, err := kafkaSecurity(config.KafkaConfig{SASL: config.KafkaSASL{Mechanism: "scram-sha-256"}}); err == nil {
		t.Fatal("unsupported mechanism should fail")
	}
}
