// Package onboarding defines personal node hints shared by the web API and CLI.
package onboarding

import "regexp"

// Account is a suggestion for local review. It never authorizes a connection.
type Account struct {
	NodeID   string `json:"node_id"`
	Login    string `json:"account"`
	Host     string `json:"ssh_host"`
	Revision string `json:"revision"`
}

var (
	nodeName  = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,254}$")
	loginName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$")
	hostName  = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,252}$")
)

// Valid permits one login name and one hostname or local OpenSSH alias.
func (a Account) Valid() bool {
	return nodeName.MatchString(a.NodeID) && loginName.MatchString(a.Login) && hostName.MatchString(a.Host)
}
