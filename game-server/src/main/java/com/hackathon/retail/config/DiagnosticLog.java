package com.hackathon.retail.config;

import io.micrometer.core.instrument.Metrics;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import java.util.Arrays;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.regex.Pattern;

/** Sampling keys and metric tags are fixed event names, never teams, IPs, or credentials. */
public final class DiagnosticLog {
    private static final Logger log = LoggerFactory.getLogger(DiagnosticLog.class);
    private static final long SAMPLE_INTERVAL_NS = 5_000_000_000L;
    private static final Pattern CONTROL_CHARACTERS = Pattern.compile("[\\p{Cntrl}]");
    private static final ConcurrentHashMap<String, Sample> samples = new ConcurrentHashMap<>();
    private static final class Sample {
        final AtomicLong total = new AtomicLong();
        final AtomicLong reported = new AtomicLong();
        final AtomicLong next = new AtomicLong();
    }
    private DiagnosticLog() {}
    public static String safe(Object value) {
        String text = CONTROL_CHARACTERS.matcher(String.valueOf(value)).replaceAll("?");
        return text.substring(0, Math.min(text.length(), 256));
    }
    public static void sampled(Logger logger, String event, String format, Object... arguments) {
        Sample sample = samples.computeIfAbsent(event, ignored -> new Sample());
        long total = sample.total.incrementAndGet(), now = System.nanoTime(), next = sample.next.get();
        if (next != 0 && now < next || !sample.next.compareAndSet(next, now + SAMPLE_INTERVAL_NS)) return;
        long suppressed = Math.max(0, total - sample.reported.getAndSet(total) - 1);
        Object[] fields = new Object[arguments.length + 3];
        fields[0] = event; fields[1] = total; fields[2] = suppressed;
        for (int i = 0; i < arguments.length; i++) fields[i + 3] = safe(arguments[i]);
        logger.warn("event={} total={} suppressed={} " + format, fields);
    }
    public static void rejection(String budget, String reason, String identity, long allowance, long periodMs) {
        Metrics.counter("game.security.rejections", "budget", budget, "reason", reason).increment();
        sampled(log, "limit." + budget + "." + reason,
            "budget={} reason={} identity={} allowance={} periodMs={}", budget, reason, identity, allowance, periodMs);
    }
    public static void committed(Logger logger, String format, Object... arguments) {
        // Capture scalar values now: entities can be changed or detached before the callback.
        Object[] fields = Arrays.stream(arguments).map(DiagnosticLog::safe).toArray();
        Runnable write = DiagnosticContext.capture(() -> logger.info(format, fields));
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override public void afterCommit() { write.run(); }
            });
        } else write.run();
    }
}
