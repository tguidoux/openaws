package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

func TestNew(t *testing.T) {
	e := tickets.New()
	assert.NotNil(t, e)
}
