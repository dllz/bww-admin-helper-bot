package extract

import (
	"net/http"
	"strconv"
	"time"
)

// limiter keeps requests within an account's limits, counted over the last minute and the last day.
type limiter struct {
	perMinute, perDay int // requests
	tokens            int // per minute
	used              []use
}

type use struct {
	at     time.Time
	tokens int
}

// freePlan is Groq's free plan. Its 200,000 tokens a day are more than 100 requests of ours can take.
// https://console.groq.com/docs/rate-limits
func freePlan() limiter { return limiter{perMinute: 10, perDay: 100, tokens: 8000} }

// wait is how long until a request of this many tokens fits. daily says it's the day's limit that is in the way.
func (l *limiter) wait(now time.Time, tokens int) (d time.Duration, daily bool) {
	for len(l.used) > 0 && now.Sub(l.used[0].at) >= 24*time.Hour {
		l.used = l.used[1:]
	}
	if n := len(l.used) - l.perDay; n >= 0 {
		return l.used[n].at.Add(24 * time.Hour).Sub(now), true
	}
	// Go back from the newest: the first one that is too many has to be a minute old.
	requests, sum := 1, tokens
	for i := len(l.used) - 1; i >= 0 && now.Sub(l.used[i].at) < time.Minute; i-- {
		requests++
		sum += l.used[i].tokens
		if requests > l.perMinute || sum > l.tokens {
			return l.used[i].at.Add(time.Minute).Sub(now), false
		}
	}
	return 0, false
}

func (l *limiter) add(now time.Time, tokens int) { l.used = append(l.used, use{now, tokens}) }

// correct sets the size of the last request, once it's known.
func (l *limiter) correct(tokens int) {
	if n := len(l.used); n > 0 {
		l.used[n-1].tokens = tokens
	}
}

// learn takes over the limits Groq reports for the account, so a paid plan is used too.
func (l *limiter) learn(h http.Header) {
	if n, err := strconv.Atoi(h.Get("X-Ratelimit-Limit-Requests")); err == nil && n > 0 { // a day
		l.perDay = n
		l.perMinute = max(10, n/(24*60)) // not reported; 10 on the free plan
	}
	if n, err := strconv.Atoi(h.Get("X-Ratelimit-Limit-Tokens")); err == nil && n > 0 { // a minute
		l.tokens = n
	}
}
