package tests

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type codedError struct{ msg string }

func (c codedError) Error() string   { return "SomethingWentWrongException: " + c.msg }
func (c codedError) Message() string { return c.msg }

func TestMessageOfDropsTheWireCode(t *testing.T) {
	assert.Equal(t, "The application does not exist.", ui.MessageOf(errors.New("ApplicationDoesNotExistException: The application does not exist.")))
	assert.Equal(t, "Queue deleted recently.", ui.MessageOf(errors.New("QueueDeletedRecently: Queue deleted recently.")), "a code without a suffix is dropped too")
	assert.Equal(t, "name is required", ui.MessageOf(errors.New("name is required")), "a plain message is kept")
	assert.Equal(t, "x: y", ui.MessageOf(errors.New("x: y")), "a lowercase prefix is not a wire code")
	assert.Equal(t, "", ui.MessageOf(nil))
}

func TestMessageOfPrefersTheMessageOfACodedError(t *testing.T) {
	assert.Equal(t, "the message", ui.MessageOf(fmt.Errorf("create: %w", codedError{msg: "the message"})), "the code is not shown and the wrapping is not either")
}
