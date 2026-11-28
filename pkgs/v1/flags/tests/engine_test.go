package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

func TestNew(t *testing.T) {
	e := flags.New()
	assert.NotNil(t, e)
}
