[![Go](https://github.com/monobilisim/caddy-json-parse/actions/workflows/go.yml/badge.svg)](https://github.com/monobilisim/caddy-json-parse/actions/workflows/go.yml)

# caddy-json-parse

Caddy v2 module for parsing json request body.

## Installation

Add it to an existing Caddy binary:

```
caddy add-package github.com/monobilisim/caddy-json-parse
```

or build one with xcaddy:

```
xcaddy build \
    --with github.com/monobilisim/caddy-json-parse
```

## Usage

`json_parse` parses the request body as json for reference as [placeholders](https://caddyserver.com/docs/caddyfile/concepts#placeholders).

### Caddyfile

Simply use the directive anywhere in a route. If set, `strict` responds with bad request if the request body is an invalid json.

```
json_parse [<strict>]
```

And reference variables via `{json.*}` placeholders. Where `*` can get as deep as possible. e.g. `{json.items.0.label}`

> [!WARNING]
> Without `strict`, a body that is **not valid JSON** is consumed and **not** handed on to
> later handlers. With `reverse_proxy` after `json_parse` this ends in `502 Bad Gateway`
> (`ContentLength=N with Body length 0`). Also, when nothing was parsed, `{json.*}`
> placeholders are left as literal text (e.g. a `header_up` sends `{json.user.name}` as is).
> Use `strict`, or keep non-JSON requests away from `json_parse` with a `Content-Type` matcher
> like the example below. See [benchmarks](benchmarks/README.md).

#### Example: relaying WhatsApp Business Manager webhooks

WhatsApp Business Manager sends the webhooks for all phone numbers of a business account to a
single callback URL. This config answers the subscription handshake and relays each message to the
backend responsible for the receiving number, based on
`entry.0.changes.0.value.metadata.display_phone_number` in the JSON body.
All hostnames, numbers and tokens here are placeholders; the verify token comes from the `TOKEN`
environment variable.
The same logic is on `:8090` in [`benchmarks/caddy/plugin.caddyfile`](benchmarks/caddy/plugin.caddyfile),
and `benchmarks/bench.sh` checks every branch of it.

```caddyfile
hooks.example.com {
	handle_path /webhook {
		route {
			# 1) Meta subscription handshake (token comes from the environment)
			@verify {
				method GET
				query hub.mode=subscribe hub.verify_token={$TOKEN}
			}
			# {query.*} shortcut fails on dotted names like hub.challenge
			respond @verify "{http.request.uri.query.hub.challenge}" 200

			@get method GET
			respond @get "Forbidden" 403

			# 2) Only JSON bodies get to json_parse
			@not_json not header Content-Type application/json*
			respond @not_json "Unsupported Media Type" 415

			# 3) json_parse holds the whole body in memory, so cap its size
			request_body {
				max_size 1MB
			}

			# 4) Parse; strict answers 400 for broken or empty JSON
			json_parse strict

			@wrong_object not vars {json.object} whatsapp_business_account
			respond @wrong_object "Unexpected object" 422

			# 5) Delivery/read receipts: acknowledge without forwarding
			@status_only vars {json.entry.0.changes.0.value.statuses.0.status} sent delivered read failed
			respond @status_only "ack" 200

			# 6) Route by the receiving phone number
			@line_a vars {json.entry.0.changes.0.value.metadata.display_phone_number} 15550000001
			rewrite @line_a /callback
			reverse_proxy @line_a app-a.internal:8000 {
				header_up X-Phone {json.entry.0.changes.0.value.metadata.display_phone_number}
				header_up X-Msg-Type {json.entry.0.changes.0.value.messages.0.type}
				header_up X-From {json.entry.0.changes.0.value.messages.0.from}
			}

			@line_b vars {json.entry.0.changes.0.value.metadata.display_phone_number} 15550000002
			rewrite @line_b /hooks/+15550000002
			reverse_proxy @line_b https://inbox.example.com {
				header_up Host {upstream_hostport}
				header_up X-Phone {json.entry.0.changes.0.value.metadata.display_phone_number}
				header_up X-Msg-Type {json.entry.0.changes.0.value.messages.0.type}
			}

			respond "No target configured for this display_phone_number" 404
		}
	}

	reverse_proxy app-a.internal:8000
}
```

| request | result |
|---|---|
| `GET ?hub.mode=subscribe&hub.verify_token=<ok>&hub.challenge=X` | `200 X` |
| any other `GET` | `403` |
| `POST` without `Content-Type: application/json` | `415` |
| broken / empty JSON | `400` |
| body over 1 MB | `413` (from `request_body`, before any parsing) |
| `object` is not `whatsapp_business_account` | `422` |
| status receipt (`statuses.0.status`) | `200 ack`, not forwarded |
| message to `15550000001` / `15550000002` | proxied to A `/callback` / B `/hooks/+15550000002`, body unchanged |
| unknown number | `404` |

### JSON

`json_parse` can be part of any route as an handler

```jsonc
{
  ...
  "routes": [
    {
      "handle": [
        {
          "handler": "json_parse",

          // if set to true, returns bad request for invalid json
          "strict": false
        },
        ...
      ]
    },
  ...
  ]
}
```

## Benchmarks

Run `benchmarks/bench.sh` (needs only podman, takes about 30 seconds). See [benchmarks/README.md](benchmarks/README.md)
for what it measures and what the results mean, and [BENCHMARK.md](BENCHMARK.md) for a full sample report.

## License

Apache 2

## Original Repository

This project is a fork of [abiosoft/caddy-json-parse](https://github.com/abiosoft/caddy-json-parse).
