# Dewee Router

The [free chat preset](docs/free-chat.md) is a portable Go package. Go 1.26
and the standard library are sufficient to build and test it.

```sh
go test ./...
go doc ./freeroute
```

The inference engine and standalone server remain staged in Dewee. This
checkout includes a [standalone configuration](examples/free.json), the
[design and extraction roadmap](docs/README.md) and an offline console preview.
The preview never sends a request.
