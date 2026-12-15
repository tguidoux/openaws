package tests

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestErrorPageNamesTheFailureAndTheWayBack(t *testing.T) {
	pages := ui.ParsePages(map[string]string{"p": `{{define "content"}}{{template "errorPage" .Data}}{{end}}`}, nil)
	render := func(e ui.ErrorPage) string {
		var b strings.Builder
		require.NoError(t, pages["p"].ExecuteTemplate(&b, "content", ui.Page{Data: e}))
		return b.String()
	}

	missing := render(ui.ErrorPage{Message: "The repository does not exist.", NotFound: true, BackHref: "/", BackText: "Repositories"})
	assert.Contains(t, missing, "<h1>Not found</h1>")
	assert.Contains(t, missing, `<div class="alert alert-error" role="alert">The repository does not exist.</div>`)
	assert.Contains(t, missing, `<a class="back-link" href="/">`, "the way back to the list")
	assert.Contains(t, missing, "Repositories")

	failed := render(ui.ErrorPage{Message: "The store is unavailable."})
	assert.Contains(t, failed, "<h1>Something went wrong</h1>")
	assert.NotContains(t, failed, "back-link", "no link when there is nowhere to go back to")

	assert.Equal(t, "Not found", ui.ErrorTitle(http.StatusNotFound))
	assert.Equal(t, "Something went wrong", ui.ErrorTitle(http.StatusInternalServerError))
}
