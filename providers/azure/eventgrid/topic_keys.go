package eventgrid

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TopicKeys returns the shared access keys of a topic.
func (m *Mock) TopicKeys(_ context.Context, topic string) (*driver.EventGridKeys, error) {
	bd, ok := m.buses.Get(topic)
	if !ok {
		return nil, errTopicNotFound(topic)
	}

	return bd.keys(), nil
}

// RegenerateTopicKey rotates key1 or key2 and returns both keys.
func (m *Mock) RegenerateTopicKey(_ context.Context, topic, keyName string) (*driver.EventGridKeys, error) {
	var out *driver.EventGridKeys

	found, err := m.buses.Mutate(topic, func(bd **busData) error {
		switch keyName {
		case driver.EventGridKey1:
			(*bd).key1Gen++
		case driver.EventGridKey2:
			(*bd).key2Gen++
		default:
			return errKeyName()
		}

		out = (*bd).keys()

		return nil
	})
	if !found {
		return nil, errTopicNotFound(topic)
	}

	if err != nil {
		return nil, err
	}

	return out, nil
}

// keys returns the shared access keys of the topic at their generations.
func (x *busData) keys() *driver.EventGridKeys {
	return &driver.EventGridKeys{
		Key1: accessKey("eventgrid", x.info.Name, driver.EventGridKey1, x.key1Gen),
		Key2: accessKey("eventgrid", x.info.Name, driver.EventGridKey2, x.key2Gen),
	}
}

func domainKey(name, which string, gen int) string {
	return accessKey("eventgrid-domain", name, which, gen)
}

// accessKey derives a shared access key from the resource name and the key's
// generation, so a rotated key differs from the one before.
func accessKey(kind, name, which string, gen int) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + name + "\x00" + which + "\x00" + strconv.Itoa(gen)))

	return base64.StdEncoding.EncodeToString(sum[:])
}

// nextKeyGen returns the generation of the key that replaces prev. It comes
// from prev, so rotating again gives another new key.
func nextKeyGen(prev string) int {
	sum := sha256.Sum256([]byte(prev))

	return int(sum[0])<<16 | int(sum[1])<<8 | int(sum[2]) | 1
}

func errTopicNotFound(name string) error {
	return errors.Newf(errors.NotFound, "topic %q not found", name)
}

func errKeyName() error {
	return errors.New(errors.InvalidArgument, "keyName must be key1 or key2")
}
