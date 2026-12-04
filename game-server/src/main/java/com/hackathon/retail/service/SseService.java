package com.hackathon.retail.service;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hackathon.retail.config.GameLifecycle;
import com.hackathon.retail.config.SseProperties;
import com.hackathon.retail.config.SecurityProperties;
import com.hackathon.retail.config.RequestRateLimiter;
import com.hackathon.retail.config.DiagnosticContext;
import com.hackathon.retail.config.DiagnosticLog;
import io.micrometer.core.instrument.Metrics;
import org.slf4j.MDC;
import jakarta.annotation.PreDestroy;
import org.springframework.beans.factory.annotation.Autowired;
import com.hackathon.retail.dto.*;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.*;
import java.util.function.Function;
import java.util.function.Supplier;

@Service
public class SseService {
    private static final Logger log = LoggerFactory.getLogger(SseService.class);
    private final Map<String, Connection> emitters = new ConcurrentHashMap<>();
    private final ObjectMapper mapper = new ObjectMapper();
    private final AtomicLong contractGeneration = new AtomicLong();
    private final AtomicLong connectionIds = new AtomicLong();
    private final GameLifecycle lifecycle;
    private final SseProperties properties;
    private final SecurityProperties security;
    private final RequestRateLimiter reconnects;
    private final Function<String, SseEmitter> emitterFactory;
    private volatile boolean closing;
    // Keep one bounded writer per authenticated team, including across reconnects.
    private final Map<String, ThreadPoolExecutor> writers = new ConcurrentHashMap<>();
    private final Set<String> stalledWriters = ConcurrentHashMap.newKeySet();
    private final ScheduledThreadPoolExecutor watchdog = new ScheduledThreadPoolExecutor(1,
        Thread.ofPlatform().daemon().name("sse-timeout").factory());

    public SseService() { this(new SseProperties(), new GameLifecycle()); }

    public SseService(SseProperties properties, GameLifecycle lifecycle) {
        this(properties, lifecycle, new SecurityProperties());
    }

    @Autowired
    public SseService(SseProperties properties, GameLifecycle lifecycle, SecurityProperties security) {
        this(properties, lifecycle, security, team -> new SseEmitter(security.getStreamLifetimeMs()));
    }

    SseService(SseProperties properties, GameLifecycle lifecycle, Function<String, SseEmitter> emitterFactory) {
        this(properties, lifecycle, new SecurityProperties(), emitterFactory);
    }

    SseService(SseProperties properties, GameLifecycle lifecycle, SecurityProperties security,
            Function<String, SseEmitter> emitterFactory) {
        this.properties = properties;
        this.lifecycle = lifecycle;
        this.emitterFactory = emitterFactory;
        this.security = security;
        this.reconnects = new RequestRateLimiter(security);
        watchdog.setRemoveOnCancelPolicy(true);
        watchdog.scheduleWithFixedDelay(this::maintenance, security.getStreamHeartbeatMs(),
            security.getStreamHeartbeatMs(), TimeUnit.MILLISECONDS);
    }

    private final class Connection {
        final SseEmitter emitter;
        final long id = connectionIds.incrementAndGet();
        final long opened = System.nanoTime();
        final Map<String, String> context = MDC.getCopyOfContextMap();
        final AtomicBoolean diagnosed = new AtomicBoolean();
        final AtomicLong events = new AtomicLong();
        final Set<Long> expired = new HashSet<>();
        final Set<Long> cancelled = new HashSet<>();
        long contractGeneration = -1;
        Connection(SseEmitter emitter) { this.emitter = emitter; }
    }

    public synchronized SseEmitter register(String teamName) {
        if (closing) {
            DiagnosticLog.rejection("stream_admission", "shutdown", teamName, 0, 0);
            throw new GameRuleException(org.springframework.http.HttpStatus.SERVICE_UNAVAILABLE,
                "STREAM_BUSY", "Server is shutting down");
        }
        if (stalledWriters.contains(teamName)) {
            DiagnosticLog.rejection("stream_admission", "stalled_writer", teamName, 1, 0);
            throw new GameRuleException(org.springframework.http.HttpStatus.SERVICE_UNAVAILABLE,
                "STREAM_BUSY", "Previous stream is still closing; retry shortly");
        }
        retireIdleWriters();
        if (!writers.containsKey(teamName) && writers.size() >= security.getMaxStreamIdentities()) {
            DiagnosticLog.rejection("stream_admission", "identity_capacity", teamName, security.getMaxStreamIdentities(), 0);
            throw new GameRuleException(org.springframework.http.HttpStatus.SERVICE_UNAVAILABLE,
                "STREAM_CAPACITY", "Stream capacity is full; retry shortly");
        }
        int attempts = security.getReconnectsPerMinute();
        if (!reconnects.allow("stream:" + teamName, attempts, 60000, attempts)) {
            throw new GameRuleException(org.springframework.http.HttpStatus.TOO_MANY_REQUESTS,
                "STREAM_RECONNECT_LIMIT", "Too many stream reconnects; retry shortly");
        }
        Connection connection = new Connection(emitterFactory.apply(teamName));
        SseEmitter emitter = connection.emitter;
        emitter.onCompletion(() -> {
            emitters.remove(teamName, connection); diagnose(teamName, connection, "completed", "async", null, 0);
        });
        emitter.onTimeout(() -> {
            emitters.remove(teamName, connection); diagnose(teamName, connection, "lifetime_timeout", "async", null, 0);
        });
        emitter.onError(e -> {
            emitters.remove(teamName, connection); diagnose(teamName, connection, "async_error", "async", e, 0);
        });
        Connection previous = emitters.put(teamName, connection);
        if (previous != null) {
            diagnose(teamName, previous, "replaced", "complete", null, 0);
            enqueue(teamName, previous, previous.emitter::complete);
        }
        if (!enqueue(teamName, connection, () -> {})) {
            DiagnosticLog.rejection("stream_admission", "queue_capacity", teamName, properties.getSseQueueCapacity(), 0);
            emitter.complete();
            throw new GameRuleException(org.springframework.http.HttpStatus.SERVICE_UNAVAILABLE,
                "STREAM_BUSY", "Stream queue is full; retry shortly");
        }
        Metrics.counter("game.sse.connections.opened").increment();
        log.debug("SSE registered: team={} connection={} lifetimeMs={} connections={} writers={}",
            DiagnosticLog.safe(teamName), connection.id, security.getStreamLifetimeMs(), emitters.size(), writers.size());
        return emitter;
    }

    /** Cleanup is replacement-safe and emitter completion shares the bounded writer. */
    public synchronized void unregister(String teamName, SseEmitter emitter) {
        Connection connection = emitters.get(teamName);
        if (connection != null && connection.emitter == emitter && emitters.remove(teamName, connection)) {
            diagnose(teamName, connection, "unregistered", "complete", null, 0);
            enqueue(teamName, connection, emitter::complete);
        }
    }

    private void maintenance() {
        try {
            broadcast("heartbeat", Map.of());
            synchronized (this) { retireIdleWriters(); }
        } catch (RuntimeException failure) {
            DiagnosticLog.sampled(log, "sse.maintenance", "exception={}", failure.getClass().getSimpleName());
        }
    }

    private void retireIdleWriters() {
        writers.entrySet().removeIf(entry -> {
            ThreadPoolExecutor writer = entry.getValue();
            if (!emitters.containsKey(entry.getKey()) && !stalledWriters.contains(entry.getKey())
                    && writer.getActiveCount() == 0 && writer.getQueue().isEmpty()) {
                writer.shutdown(); return true;
            }
            return false;
        });
    }

    public int getConnectionCount() { return emitters.size(); }

    /** Team names with a live SSE connection — these are "ready": they will receive auction events. */
    public java.util.Set<String> getConnectedTeams() {
        return java.util.Set.copyOf(emitters.keySet());
    }

    public void broadcastTick(TickEvent event) { broadcast("tick", event); }
    public void broadcastAuction(AuctionEvent event) { broadcast("auction", event); }
    public void broadcastZoneStats(ZoneStatsEvent event) { broadcast("zone-stats", event); }

    public void sendMarket(String teamName, MarketEvent event) { send(teamName, "market", event); }

    /**
     * Callers build the current live contracts and all retained terminal IDs for this team.
     * Only terminal IDs not yet sent on this connection go on the wire. A fresh connection
     * therefore receives the full terminal history, even after a missed send or disconnect.
     */
    public void sendContracts(String teamName, Supplier<ContractsEvent> buildEvent) {
        long generation = contractGeneration.get();
        lifecycle.afterCommit(() -> {
            // Resolve the connection after commit: a reconnect during the transaction must
            // receive its outcome even if its initial snapshot preceded the commit.
            Connection connection = emitters.get(teamName);
            if (connection == null) return;
            // Read only for a connected team, after commit, including a reconnect racing the write.
            ContractsEvent event = buildEvent.get();
            enqueue(teamName, connection, "contracts", () -> {
                if (emitters.get(teamName) != connection) return;
                if (generation != contractGeneration.get()) return;
                if (connection.contractGeneration != generation) {
                    connection.expired.clear();
                    connection.cancelled.clear();
                    connection.contractGeneration = generation;
                }
                List<Long> expired = event.expired().stream()
                    .filter(id -> !connection.expired.contains(id)).toList();
                List<Long> cancelled = event.cancelled().stream()
                    .filter(id -> !connection.cancelled.contains(id)).toList();
                Set<Long> newlyEnded = new HashSet<>(expired);
                newlyEnded.addAll(cancelled);
                // A snapshot racing with a committed update must not resurrect a contract
                // whose terminal state this connection has already received.
                var live = event.contracts().stream()
                    .filter(contract -> !connection.expired.contains(contract.contractId())
                        && !connection.cancelled.contains(contract.contractId())
                        && !newlyEnded.contains(contract.contractId())).toList();
                if (send(teamName, connection, "contracts", new ContractsEvent(live, expired, cancelled))) {
                    connection.expired.addAll(expired);
                    connection.cancelled.addAll(cancelled);
                }
            });
        });
    }

    /** Invalidate pending old-game sends and lazily clear each connection after a committed reset. */
    public void resetContractHistory() {
        // No I/O here: invalidate history at commit, before the next mutation can start.
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override public void afterCommit() { contractGeneration.incrementAndGet(); }
            });
        } else contractGeneration.incrementAndGet();
    }

    /** Send one named event to a single team's emitter (used for snapshot-on-connect). */
    public void sendTo(String teamName, String eventName, Object data) { send(teamName, eventName, data); }

    private void broadcast(String eventName, Object data) {
        long generation = lifecycle.generation();
        lifecycle.afterCommit(() -> {
            if (generation != lifecycle.generation()) return;
            emitters.forEach((team, connection) -> queueSend(team, connection, eventName, data, generation));
        });
    }

    private void send(String teamName, String eventName, Object data) {
        long generation = lifecycle.generation();
        lifecycle.afterCommit(() -> {
            Connection connection = emitters.get(teamName);
            if (connection != null) queueSend(teamName, connection, eventName, data, generation);
        });
    }

    private void queueSend(String team, Connection connection, String eventName, Object data, long generation) {
        enqueue(team, connection, eventName, () -> {
            if (emitters.get(team) == connection && lifecycle.generation() == generation) {
                send(team, connection, eventName, data);
            }
        });
    }

    private boolean enqueue(String team, Connection connection, Runnable action) {
        return enqueue(team, connection, "lifecycle", action);
    }
    private synchronized boolean enqueue(String team, Connection connection, String event, Runnable action) {
        if (closing) return false;
        if (!writers.containsKey(team) && writers.size() >= security.getMaxStreamIdentities()) return false;
        ThreadPoolExecutor writer = writers.computeIfAbsent(team, ignored -> {
            var executor = new ThreadPoolExecutor(1, 1, properties.getSseSendTimeoutMs(),
                TimeUnit.MILLISECONDS, new ArrayBlockingQueue<>(properties.getSseQueueCapacity()),
                Thread.ofPlatform().daemon().name("sse-writer").factory());
            executor.allowCoreThreadTimeOut(true);
            return executor;
        });
        long queued = System.nanoTime();
        Runnable contextual = DiagnosticContext.capture(() -> {
            // Heartbeats and async callbacks start without a request/game-loop context.
            if (MDC.get("game") == null && connection.context != null) MDC.setContextMap(connection.context);
            MDC.put("team", DiagnosticLog.safe(team));
            action.run();
        });
        try {
            writer.execute(DiagnosticContext.capture(() -> {
                long started = System.nanoTime();
                Metrics.timer("game.sse.queue.wait").record(started - queued, TimeUnit.NANOSECONDS);
                Thread sender = Thread.currentThread();
                Object monitor = new Object();
                boolean[] running = {true};
                ScheduledFuture<?> timeout;
                try { timeout = watchdog.schedule(DiagnosticContext.capture(() -> {
                    synchronized (monitor) {
                        if (!running[0]) return;
                        stalledWriters.add(team);
                        emitters.remove(team, connection);
                        diagnose(team, connection, "send_timeout", event, null, System.nanoTime() - started);
                        sender.interrupt();
                    }
                }), properties.getSseSendTimeoutMs(), TimeUnit.MILLISECONDS);
                } catch (RejectedExecutionException stopped) { return; }
                try {
                    try { contextual.run(); }
                    finally {
                        // Completion can take the emitter's write lock; it shares the send timeout.
                        if (emitters.get(team) != connection) connection.emitter.complete();
                    }
                }
                finally {
                    synchronized (monitor) {
                        running[0] = false;
                        stalledWriters.remove(team);
                    }
                    timeout.cancel(false);
                    Thread.interrupted();
                }
            }));
            return true;
        } catch (RejectedExecutionException full) {
            // A reconnect cannot create a new writer while an old socket is stuck.
            emitters.remove(team, connection);
            diagnose(team, connection, "queue_overflow", event, full, 0);
            return false;
        }
    }

    @PreDestroy
    public synchronized void shutdown() {
        closing = true;
        emitters.forEach((team, connection) -> diagnose(team, connection, "shutdown", "complete", null, 0));
        writers.values().forEach(ThreadPoolExecutor::shutdownNow);
        watchdog.shutdownNow();
    }

    private boolean send(String teamName, Connection connection, String eventName, Object data) {
        long started = System.nanoTime();
        try {
            String json = mapper.writeValueAsString(data);
            connection.emitter.send(SseEmitter.event().name(eventName).data(json));
            connection.events.incrementAndGet();
            return true;
        } catch (Exception e) {
            diagnose(teamName, connection, "send_failure", eventName, e, System.nanoTime() - started);
            emitters.remove(teamName, connection);
            return false;
        } finally {
            Metrics.timer("game.sse.send.duration").record(System.nanoTime() - started, TimeUnit.NANOSECONDS);
        }
    }

    private void diagnose(String team, Connection connection, String reason, String event, Throwable error, long sendNs) {
        if (!connection.diagnosed.compareAndSet(false, true)) return;
        long age = System.nanoTime() - connection.opened;
        Metrics.counter("game.sse.disconnects", "reason", reason).increment();
        Metrics.timer("game.sse.connection.duration", "reason", reason).record(age, TimeUnit.NANOSECONDS);
        ThreadPoolExecutor writer = writers.get(team);
        int depth = writer == null ? 0 : writer.getQueue().size();
        String exception = error == null ? "none" : error.getClass().getSimpleName();
        Throwable cause = error;
        for (int i = 0; cause != null && cause.getCause() != null && cause.getCause() != cause && i < 8; i++) cause = cause.getCause();
        String root = cause == null ? "none" : cause.getClass().getSimpleName();
        try (var ignored = DiagnosticContext.open()) {
            if (MDC.get("game") == null && connection.context != null) MDC.setContextMap(connection.context);
            MDC.put("team", DiagnosticLog.safe(team));
            if (reason.equals("send_timeout") || reason.equals("queue_overflow") || error != null)
                DiagnosticLog.sampled(log, "sse." + reason,
                    "reason={} team={} connection={} eventType={} ageMs={} sentEvents={} queueDepth={} sendMs={} exception={} cause={}",
                    reason, team, connection.id, event, age / 1_000_000, connection.events.get(), depth, sendNs / 1_000_000, exception, root);
            else log.debug("SSE closed: reason={} team={} connection={} ageMs={} sentEvents={}",
                reason, DiagnosticLog.safe(team), connection.id, age / 1_000_000, connection.events.get());
        }
    }
}
