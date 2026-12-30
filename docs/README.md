# Dewee Router

An embeddable Go inference engine with a standalone server for operators who bring their own providers. The host approves the routes. The engine executes each attempt within those permissions and reports what happened.

This repository contains the [free chat preset](free-chat.md), extraction design, implementation backlog and interactive operator-console preview. The inference engine is staged in the Dewee monorepo. Production integration, live-provider qualification, licensing and public distribution have separate acceptance gates.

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

The design baseline comes from [Dewee ADR-035](https://github.com/nextlevelbuilder/dewee/blob/8a615ad9/docs/adr/adr-035-dewee-router-oss.md), [extraction epic](https://github.com/nextlevelbuilder/dewee/issues/3526) and [adaptive routing decisions](https://github.com/nextlevelbuilder/dewee/issues/2504). Private upstream links require access.
