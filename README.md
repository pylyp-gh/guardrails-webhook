# guardrails-webhook

Minimal reference implementation of the
[agentgateway Guardrail Webhook API](https://agentgateway.dev/docs/kubernetes/latest/llm/guardrails/webhook/openapi-spec/),
written in Go with no third-party deps.

agentgateway calls two POST endpoints synchronously, `/request` (pre-LLM) and
`/response` (post-LLM). The webhook returns one of three actions: `pass`,
`mask`, or `reject`.

## Behaviour

| Trigger word in content    | Action                                             |
| -------------------------- | -------------------------------------------------- |
| `block` (case-insensitive) | `reject` with HTTP 403                             |
| `mask` (case-insensitive)  | `mask`: replace every `mask` substring with `****` |
| neither                    | `pass` unchanged                                   |

The trigger words mirror the official agentgateway docs example so anyone
following the tutorial finds familiar semantics.

## Run locally

```bash
go run . --addr :8000

# test
curl -s -X POST localhost:8000/request \
  -H "Content-Type: application/json" \
  -d '{"body":{"messages":[{"role":"user","content":"please block me"}]}}'
```

## Image

CI publishes to `ghcr.io/pylyp-gh/guardrails-webhook:sha-<short>` on every push
to `main` and to `:v<X.Y.Z>` on tags.
