package application

import "context"

// Confirmation and Inquiry are the two public contracts of the checkout module.
type Confirmation interface {
	Run(ctx context.Context, id string) (Result, error)
}

type Inquiry interface {
	Get(ctx context.Context, id string) (Summary, error)
}
