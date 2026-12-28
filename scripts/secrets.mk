.PHONY: lint-secrets
lint-secrets:
	gitleaks git --log-opts="--all" --redact --config .gitleaks.toml .
