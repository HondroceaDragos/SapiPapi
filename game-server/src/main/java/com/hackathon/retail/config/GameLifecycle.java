package com.hackathon.retail.config;

import com.hackathon.retail.service.GameRuleException;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Component;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import io.micrometer.core.instrument.Metrics;
import java.util.concurrent.TimeUnit;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.locks.ReentrantLock;

/** Single-instance game boundary. No network I/O runs while the game lock is held. */
@Component
public class GameLifecycle {
    public static final String REQUEST_GENERATION = GameLifecycle.class.getName() + ".generation";
    private static final Logger log = LoggerFactory.getLogger(GameLifecycle.class);
    private final ReentrantLock lock = new ReentrantLock(true);
    private final AtomicLong generation = new AtomicLong();
    private final ThreadLocal<List<Runnable>> afterUnlock = new ThreadLocal<>();

    @FunctionalInterface
    public interface Action { Object run() throws Throwable; }

    public long generation() { return generation.get(); }
    public void invalidate() { generation.incrementAndGet(); }
    public boolean heldByCurrentThread() { return lock.isHeldByCurrentThread(); }

    public Object mutate(long expectedGeneration, Action action) throws Throwable {
        long waiting = System.nanoTime();
        lock.lock();
        boolean outermost = lock.getHoldCount() == 1;
        if (outermost) Metrics.timer("game.lock.wait").record(System.nanoTime() - waiting, TimeUnit.NANOSECONDS);
        if (outermost) afterUnlock.set(new ArrayList<>());
        List<Runnable> callbacks = List.of();
        boolean deferUnlock = false;
        try {
            if (expectedGeneration != generation.get()) {
                throw GameRuleException.conflict("GAME_RESET", "The game was reset; refresh game state before retrying");
            }
            // Service calls can join a transaction started by their caller. In that
            // case its completion, not the method return, owns the final unlock.
            if (outermost && TransactionSynchronizationManager.isActualTransactionActive()) {
                TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                    @Override public void afterCompletion(int status) {
                        List<Runnable> pending = afterUnlock.get();
                        afterUnlock.remove();
                        lock.unlock();
                        runCallbacks(pending);
                    }
                });
                deferUnlock = true;
            }
            return action.run();
        } finally {
            if (outermost && !deferUnlock) {
                callbacks = afterUnlock.get();
                afterUnlock.remove();
            }
            if (!deferUnlock) lock.unlock();
            runCallbacks(callbacks);
        }
    }

    private void runCallbacks(List<Runnable> callbacks) {
        for (Runnable callback : callbacks) {
            try { callback.run(); }
            catch (RuntimeException e) { log.warn("Post-commit notification failed", e); }
        }
    }

    public void afterCommit(Runnable callback) {
        Runnable contextual = DiagnosticContext.capture(callback);
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override public void afterCommit() { afterUnlock(contextual); }
            });
        } else afterUnlock(contextual);
    }

    private void afterUnlock(Runnable callback) {
        List<Runnable> callbacks = afterUnlock.get();
        if (callbacks == null) callback.run();
        else callbacks.add(callback);
    }
}
