package main

import "net/http"

func newReq(auth string) *http.Request {
	r, _ := http.NewRequest("GET", "/", nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	return r
}
