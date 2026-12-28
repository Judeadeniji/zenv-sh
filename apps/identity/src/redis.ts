import Redis from "ioredis"
import { env } from "./env.js"

/** Shared Redis client for Better Auth secondary storage (sessions, rate limits). */
export const redis = new Redis(env.REDIS_URL, {
	// Better Auth issues many sequential commands; avoid ioredis retry limits on each op.
	maxRetriesPerRequest: null,
})

/**
 * Dedicated client for the /health probe. It must not share the auth
 * client's retry policy: with maxRetriesPerRequest: null, a ping
 * issued while Redis is disconnected queues indefinitely, so repeated
 * health checks during an outage accumulate pending commands even if
 * each HTTP response times out. This client bounds the command
 * itself: no offline queue, a 1s command timeout, and single-flight
 * below so at most one probe is ever outstanding.
 */
const redisHealth = new Redis(env.REDIS_URL, {
	maxRetriesPerRequest: 0,
	enableOfflineQueue: false,
	commandTimeout: 1000,
	connectTimeout: 1000,
	retryStrategy: (times) => Math.min(times * 200, 2000),
})
// Connection errors surface through pingRedisHealth; without a
// listener ioredis would emit them as unhandled 'error' events.
redisHealth.on("error", () => {})

let healthPingInFlight: Promise<void> | null = null

/** Ping Redis for health reporting, bounded to about one second. */
export function pingRedisHealth(): Promise<void> {
	if (!healthPingInFlight) {
		healthPingInFlight = (async () => {
			try {
				await redisHealth.ping()
			} finally {
				healthPingInFlight = null
			}
		})()
	}
	return healthPingInFlight
}
