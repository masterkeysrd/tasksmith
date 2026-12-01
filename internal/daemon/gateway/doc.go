// Package gateway manages model provider lifecycles and instantiates client
// interfaces for LLM completions, probabilistic decision models, and dense
// vector embeddings.
//
// The gateway operates on strongly-typed in-memory domain configurations
// ([Config]), leaving manifest parsing, inheritance, and disk watching to the
// workspace layer. For System One consumers, [DecisionQuestions] bridges WARP
// decision rubrics into Loom [github.com/masterkeysrd/loom/decision.Question]
// values. Provider adapters live in the providers subpackage. The auth
// subpackage manages credentials, authentication transports, and OAuth sessions.
//
// # Content-Addressable Gateway Pool
//
// To maximize connection reuse and eliminate cache invalidation bugs, gateways
// are pooled by a deterministic configuration hash ([Config.Fingerprint]).
// Workspaces, worktrees, or subagents with identical provider configurations and
// credentials automatically share the same [Gateway] instance and HTTP connection
// pools. When configurations change, the pool instantiates a new gateway entry
// while gracefully draining previous instances.
//
// # Workload Systems
//
// The gateway supports three distinct AI workload systems:
//
//   - System One (Decision): Fast, calibrated probabilistic evaluation models
//     represented by [github.com/masterkeysrd/loom/decision.Model]. When a provider
//     natively supports decision evaluation (such as Ollama with nimble-v3 or TypeSafe
//     with jev-latest), the gateway constructs a native decision backend. For providers
//     or models supporting only text completion, the gateway transparently wraps the
//     completion model using Loom's structured decision adapter ([decision.NewFromLLM]).
//
//   - System Two (Completion): Conversational, reasoning, and tool-augmented models
//     represented by [github.com/masterkeysrd/loom/llm.Model]. These models power
//     agent planning, interactive dialogues, and complex execution loops.
//
//   - System Three (Embedding): Dense vector representation models represented by
//     [github.com/masterkeysrd/loom/embedding.Model], supporting similarity search,
//     retrieval-augmented generation (RAG), and semantic indexing.
//
// # Authentication & Fault Isolation
//
// Credential resolution and provider initialization follow explicit, predictable
// rules:
//
//   - Environment Credentials: Named environment credentials read the injected
//     [Config.Env] map first and fall back to host [os.Getenv] when a key is
//     absent or empty. The gateway never searches the local filesystem for
//     dot-env files.
//   - File Authentication: If a credential file path is specified, it must point to
//     an explicit, readable file.
//   - Per-Provider Fault Isolation: Per-provider credential and configuration
//     errors are isolated to the affected provider and surfaced on
//     [ProviderInfo.Warning] rather than failing [New] for healthy peer providers.
package gateway
