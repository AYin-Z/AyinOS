# Feishu v2 adapter

Pass authenticated Feishu v2 envelopes to the adapter. `ParseMessageThread` resolves a tenant/chat/thread address for human messages. Register outbound message receipts with `TrackReactionTarget` so `ReceiveReaction` can route a thumbs-down to the correct thread and return a Lens rework signal. The existing `Receive`, `Book` and `ProjectQuery` entry points retain their offline scope.

`RunCard` accepts ordered deltas and an optional final event. Each publisher invocation maps to one CardKit call. Use create for the first entity, full replace for coalesced body snapshots and the terminal card, and the settings endpoint to close the stream. Send the created card to IM using the original reply reservation. Hold the delivery fence across policy checks and the send. Select the status-only payload when the current destination, space or taint blocks full delivery. [Feishu streaming updates](https://open.feishu.cn/document/cardkit-v1/streaming-updates-openapi-overview?lang=en-US)

`OpenDefault` uses 10,000 monthly calls. CardKit and old message replies share the same UTC tenant quota. The initial reservation includes calls needed to close a started stream and publish its terminal state. At 80% usage, new output switches to compact summaries. Below three remaining calls the adapter reserves a compact path. With one remaining call, it creates a summary card at completion.

Use `BindCardAction` with the actual sent message ID, allowed actor, action kind, approval level, ID and digest. Return the toast from `HandleCardCallback` immediately. The controller verifies authorization and executes new intents asynchronously, using tenant and the first event ID as its idempotency key. `LookupActionIntent` recovers a committed intent by delivery ID. After a storage failure or ACK timeout, reconcile the delivery ID before dispatching. A committed intent keeps its original idempotency key. Ring-0 uses `CardFinal.ForgeURL` on the configured independent Forge origin and binds no callback action.

The transport owns Feishu authentication, WebSocket or HTTP delivery, and live tenant testing. The controller owns Axis and Lens dispatch.
