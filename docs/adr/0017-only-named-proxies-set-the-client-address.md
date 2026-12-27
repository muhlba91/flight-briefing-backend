# 17. Only Named Proxies Set the Client Address

Accepted, 2026-12-27

## Context

The login rate limit counts requests by client address. [ADR 4](0004-generic-oidc-and-sessions.md) takes that address from `X-Forwarded-For` when the peer is on a loopback, link-local or private network, so any client on such a network can forge it and pass the limit.

## Decision

`X-Forwarded-For` counts only from the networks in `TRUSTED_PROXIES`. The list replaces the default, which is loopback. The limit counts an IPv6 `/64` network as one address.

This changes ADR 4 in two points: which peers may set the client address and what the limit counts as one client.

## Alternatives

- **Keep trusting private networks:** needs no setting behind a proxy, but lets every neighbor in the network choose its address. It is the close second.
- **Trust no forwarded address:** cannot be forged, but all users behind a proxy always share one limit.

## Consequences

- A proxy which is not on loopback must be named, otherwise all its users share one limit.
