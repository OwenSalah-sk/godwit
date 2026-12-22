// propose_cleanup's view (bun run views builds it into mcpserver/views/cleanup.html).
import { type CatalogData, createCatalog } from "mygo-runtime/i18n";
import { callTool, connect, locale } from "./bridge";
import { render, type T } from "./cleanup";

// bun run views defines it: the catalogs' mcp_cleanup_ messages, not the app's whole catalog.
declare const MCP_CATALOG: CatalogData;

const catalog = createCatalog(MCP_CATALOG);
const t: T = (key, ...args) =>
  catalog.format(locale(), key, Object.fromEntries(args.map((a, i) => [`arg${i + 1}`, a])));

const root = document.body;
// The button only opens the list in Godwit (open_cleanup); the user confirms there, never here.
connect("cleanup", (r) =>
  render(root, r, t, (id, ids) => callTool("open_cleanup", { list_id: id, message_ids: ids })),
);
