# Thin wrapper around deploy/scripts/*.sh — run `make help`.
#   make up                     build images from the staging tree and start the stack
#   make deploy TAG=v1.2.0      production: pull registry images and roll them out
# Dev hot reload is driven by dzb (see docs/zh/docs/deploy.md): `dzb local` runs
# postgres/redis in Docker plus air/Vite on the host; `dzb wsl` (Windows default)
# forwards the same orchestration into WSL.
# Override WORKSPACE_DIR / ENV_FILE on the command line when needed:
#   make up WORKSPACE_DIR=/path/to/staging ENV_FILE=/etc/dragz/.env

SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

WORKSPACE_DIR ?= $(abspath $(CURDIR)/../system)
ENV_FILE ?= $(CURDIR)/deploy/.env
export WORKSPACE_DIR ENV_FILE

.PHONY: help env build up down ps logs migrate healthcheck backup restore rollback deploy prod-down clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

env: ## Create deploy/.env from deploy/.env.example when missing
	@test -f "$(ENV_FILE)" || { cp deploy/.env.example "$(ENV_FILE)"; echo "created $(ENV_FILE) — edit the secrets before going to production"; }

build: ## Build the server and admin images from the staging tree
	bash deploy/scripts/deploy.sh --build-only

up: ## Build (when needed) and start the full stack
	bash deploy/scripts/deploy.sh

down: ## Stop the stack (volumes are kept)
	bash deploy/scripts/deploy.sh --down

ps: ## Show stack containers and health
	bash deploy/scripts/deploy.sh --ps

logs: ## Follow stack logs
	bash deploy/scripts/deploy.sh --logs

migrate: ## Apply pending core migrations and re-assert RLS role passwords
	bash deploy/scripts/migrate.sh

healthcheck: ## Check that every service is healthy
	bash deploy/scripts/healthcheck.sh

backup: ## Dump the database (and uploads) into deploy/backups
	bash deploy/scripts/backup.sh

restore: ## Restore a dump: make restore FILE=deploy/backups/db-<ts>.dump
	@test -n "$(FILE)" || { echo "usage: make restore FILE=<dump file>" >&2; exit 2; }
	bash deploy/scripts/restore.sh "$(FILE)"

rollback: ## Roll back to the previous production tag (or TAG=<tag>)
	bash deploy/scripts/rollback.sh $(if $(TAG),--tag "$(TAG)")

deploy: ## Production deploy of prebuilt images: make deploy TAG=v1.2.0
	bash deploy/scripts/deploy.sh --prod $(if $(TAG),--tag "$(TAG)")

prod-down: ## Stop the production stack
	bash deploy/scripts/deploy.sh --prod --down

clean: ## Remove local build artifacts (.build-assets, dist)
	rm -rf .build-assets dist
