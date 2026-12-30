# Dewee Router

An embeddable Go inference engine with a standalone server for operators who bring their own providers. The host approves the routes. The engine executes each attempt within those permissions and reports what happened.

The Go library and standalone server share a [free chat preset](free-chat.md) and a scoped BYOK contract. The console below is a design preview.

## Explore the console

Clone the repository and open [preview/index.html](../preview/index.html) in a browser. The three files in `preview/` run together from disk, including offline. All traffic, provider names, usage reports and scopes are synthetic. Changes last until reload.

Try **Route plans → chat → Simulate plan → Primary refusal**. Inspect the resulting trace to see the primary refusal and the reserve completion. Pause the reserve in Connections and repeat. On Configuration, load the incompatible example and validate it to see the proposed operation check.

## Design library

Open **Offline demo** in the header to preview loading, empty, stale, denied and failed views. **Restore demo view** returns to the populated screen.

![Operator overview showing request volume, completion, fallback activity and operation mix](console-overview.png)

- [Product and behavior specification](product-spec.md)
- [Architecture, boundaries and execution flow](architecture.md)
- [Architecture decisions](adr/README.md)
- [Feature catalogue and screen inventory](feature-catalogue.md)
- [Design system and UI delivery contract](design-system.md)
- [Roadmap and implementation work packages](roadmap.md)

See the [architecture decisions](adr/README.md) and [public roadmap](roadmap.md).
