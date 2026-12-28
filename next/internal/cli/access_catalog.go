package cli

import (
	"strings"

	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

func isAccessCommand(path string) bool {
	group, _, _ := strings.Cut(path, ".")
	switch group {
	case "registry", "auth", "login", "logout", "context", "password", "user", "token", "cert", "ca", "session", "server":
		return true
	}
	return false
}

func accessCommands(add func(ck.Command, error)) {
	type args struct {
		Name    string `json:"name"`
		User    string `json:"user"`
		ID      string `json:"id"`
		TTL     string `json:"ttl"`
		URL     string `json:"url"`
		CA      string `json:"ca_cert"`
		Cert    string `json:"client_cert"`
		Key     string `json:"client_key"`
		Out     string `json:"out"`
		File    string `json:"cert"`
		CSR     string `json:"csr"`
		Save    bool   `json:"save_root_token"`
		Confirm bool   `json:"confirm"`
	}
	def := func(path, summary, example string, opts ...ck.Option) {
		example = strings.TrimSpace("tariboy " + strings.ReplaceAll(path, ".", " ") + " " + example)
		add(ck.Define[args](path, append(opts, ck.Local(), ck.Summary(summary), ck.Description(summary+"."), ck.Examples(example))...))
	}
	profile := ck.Arg("name").Help("Context name")
	cert := ck.Flag("client_cert").Required().Help("Client PEM chain")
	key := ck.Flag("client_key").Required().Help("Private client PEM key")
	def("context.add", "Copy client credentials to a new profile", "team --url https://example.com --client-cert client.pem --client-key client.key", profile.Required(), ck.Flag("url").Required().Help("HTTPS server origin"), cert, key, ck.Flag("ca_cert").Help("Server CA PEM instead of system roots"))
	def("context.replace", "Replace the client certificate for the same server and user", "team --client-cert client.pem --client-key client.key", profile.Required(), cert, key)
	def("context.use", "Select the default context", "team", profile.Required())
	def("context.delete", "Delete local copies only, log out first", "team", profile.Required())
	def("context.show", "Show context and server", "", profile)
	def("context.list", "List available contexts", "")
	save := ck.Flag("save_root_token").Help("Save privately instead of printing")
	def("auth.init", "Initialize secure access with the daemon stopped", "--save-root-token", save)
	def("auth.root-token.reset", "Replace the root token with the daemon stopped", "--save-root-token", save)
	user := ck.Arg("user").Help("Login name")
	def("login", "Start a session with a hidden password or one line on stdin", "alice", user)
	def("logout", "Revoke and forget the current session", "")
	def("password.change", "Enter current and new passwords on separate lines", "")
	def("user.create", "Create a user with a hidden password or one line on stdin", "alice", user.Required())
	def("user.reset-password", "Read a new password and revoke sessions", "alice", user.Required())
	def("user.delete", "Delete a user and revoke access", "alice", user.Required())
	def("user.list", "List users", "")
	owner := ck.Flag("user").Help("User to manage as root")
	label := ck.Flag("name").Required().Help("Credential name")
	for _, kind := range []string{"cert", "token", "session"} {
		def(kind+".list", "List "+kind+" records", "", owner)
		def(kind+".revoke", "Revoke a "+kind, "ID", ck.Arg("id").Required().Help("Credential ID"))
	}
	def("token.create", "Issue an API token once", "--name automation", owner, label, ck.Flag("ttl").Help("Duration or never (default 90 days)"))
	out := ck.Flag("out").Required().Help("New private output directory")
	def("cert.issue", "Issue a client key and certificate", "alice --name laptop --out alice", user.Required(), label, out)
	def("cert.csr", "Generate a local private key and signing request", "--out laptop", out)
	def("cert.sign", "Sign a client request", "alice --name laptop --csr client.csr --out signed", user.Required(), label, ck.Flag("csr").Required().Help("PEM signing request"), out)
	def("cert.import", "Register a client certificate", "alice --name laptop --cert client.pem", user.Required(), label, ck.Flag("cert").Required().Help("PEM certificate chain"))
	def("ca.show", "Print the public CA certificate", "")
	def("ca.rotate", "Replace the built-in CA and invalidate old chains", "--confirm", ck.Flag("confirm").Required().Help("Confirm CA replacement"))
	def("server.renew", "Issue a new built-in server certificate", "")
}
