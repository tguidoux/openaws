package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceCookiesAreScopedToTheServicePrefix(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Add("Set-Cookie", (&http.Cookie{Name: "opentickets_actor", Value: "mbr-1", Path: "/", Domain: "tickets.internal", HttpOnly: true}).String())
	resp.Header.Add("Set-Cookie", (&http.Cookie{Name: sessionCookie, Value: "stolen", Path: "/"}).String())
	scopeSetCookies(resp, "/services/tickets")

	cookies := resp.Cookies()
	require.Len(t, cookies, 1, "a service can never overwrite the console session")
	assert.Equal(t, "opentickets_actor", cookies[0].Name)
	assert.Equal(t, "/services/tickets/", cookies[0].Path)
	assert.Empty(t, cookies[0].Domain)
	assert.True(t, cookies[0].HttpOnly)

	in := httptest.NewRequest(http.MethodGet, "/services/tickets/w/acme", nil)
	in.AddCookie(&http.Cookie{Name: sessionCookie, Value: "secret"})
	in.AddCookie(&http.Cookie{Name: "opentickets_actor", Value: "mbr-1"})
	out := httptest.NewRequest(http.MethodGet, "http://tickets/w/acme", nil)
	out.Header.Set("Cookie", "leftover=1")
	forwardServiceCookies(in, out)
	_, err := out.Cookie(sessionCookie)
	assert.ErrorIs(t, err, http.ErrNoCookie, "the console session never reaches services")
	c, err := out.Cookie("opentickets_actor")
	require.NoError(t, err)
	assert.Equal(t, "mbr-1", c.Value)
	_, err = out.Cookie("leftover")
	assert.ErrorIs(t, err, http.ErrNoCookie)
}

func TestProxyForwardsServiceCookies(t *testing.T) {
	var gotCookie string
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("opentickets_actor"); err == nil {
			gotCookie = c.Value
		}
		http.SetCookie(w, &http.Cookie{Name: "opentickets_actor", Value: "mbr-1", Path: "/"})
		http.Redirect(w, r, "/w/acme", http.StatusSeeOther)
	}))
	defer svc.Close()
	target, _ := url.Parse(svc.URL)
	p := newServiceProxy("tickets", target, "", func(*http.Request) string { return "" })

	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/services/tickets/w/acme/actor", nil))
	assert.Equal(t, "/services/tickets/w/acme", rec.Header().Get("Location"))
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, "/services/tickets/", cookies[0].Path)

	req := httptest.NewRequest(http.MethodGet, "/services/tickets/w/acme", nil)
	req.AddCookie(&http.Cookie{Name: "opentickets_actor", Value: "mbr-1"})
	p.ServeHTTP(httptest.NewRecorder(), req)
	assert.Equal(t, "mbr-1", gotCookie)
}

func TestProxySignsInToServiceUIsWithTheOpenAWSToken(t *testing.T) {
	var gotAuth string
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
	}))
	defer svc.Close()
	target, _ := url.Parse(svc.URL)
	p := newServiceProxy("sqs", target, "shared-token", func(*http.Request) string { return "" })

	req := httptest.NewRequest(http.MethodGet, "/services/sqs/", nil)
	req.Header.Set("Authorization", "Bearer browser-supplied")
	p.ServeHTTP(httptest.NewRecorder(), req)
	assert.Equal(t, "Bearer shared-token", gotAuth, "the browser's Authorization header is replaced by the console token")
}
