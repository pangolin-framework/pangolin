package shipment

import (
	"bytes"
	"errors"
)

var Unsupported = errors.New("unsupported or missing version")

func Upgrade(version int, b []byte) ([]byte, error) {
	var x Batch
	switch version {
	case 1:
		if e := x.ReadV1(b); e != nil {
			return nil, e
		}
		return x.EncodeV2()
	case 2:
		if e := x.ReadV2(b); e != nil {
			return nil, e
		}
		return bytes.Clone(b), nil
	default:
		return nil, Unsupported
	}
}
