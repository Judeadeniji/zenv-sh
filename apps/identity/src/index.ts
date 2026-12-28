import { serve } from "@hono/node-server";
import { Hono } from "hono";
import { cors } from "hono/cors";
import { logger } from "hono/logger";
import { auth } from "./auth.js";
import { env } from "./env.js";
import { pingRedisHealth } from "./redis.js";

const app = new Hono()
.basePath("/api");

const trustedOrigins = env.TRUSTED_ORIGINS
  ? env.TRUSTED_ORIGINS.split(",").map((s) => s.trim())
  : [];

app.use(logger());

app.use(
  "/auth/*",
  cors({
    origin: trustedOrigins,
    credentials: true,
    allowHeaders: ["Content-Type", "Authorization"],
    allowMethods: ["GET", "POST", "PUT", "DELETE", "OPTIONS"],
  }),
);

app.all("/auth/*", (c) => auth.handler(c.req.raw));

// HEAD included: healthcheckers commonly probe with HEAD (wget --spider),
// and a GET-only route does not answer it. Redis holds sessions and rate
// limits, so health includes a bounded ping: 503 when Redis is
// unreachable, instead of reporting ok while auth cannot serve sessions.
// pingRedisHealth uses a dedicated client whose command lifetime is
// bounded (no offline queue, 1s command timeout, single-flight), so
// repeated probes during an outage cannot accumulate queued commands
// on the shared auth client. The compose healthcheck retries cover
// brief blips.
app.on(["GET", "HEAD"], "/health", async (c) => {
  try {
    await pingRedisHealth();
    return c.json({ status: "ok", redis: "ok" });
  } catch {
    return c.json({ status: "degraded", redis: "unreachable" }, 503);
  }
});

const port = env.PORT;

serve({ fetch: app.fetch, port }, (i) => {
  console.log(`zenv-auth listening on ${process.env.PORTLESS_URL || "localhost:"+i.port}`);
});
