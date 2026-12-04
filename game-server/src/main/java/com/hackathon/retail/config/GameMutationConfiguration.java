package com.hackathon.retail.config;

import org.aopalliance.intercept.MethodInterceptor;
import org.springframework.aop.support.AopUtils;
import org.springframework.aop.support.DefaultPointcutAdvisor;
import org.springframework.aop.support.StaticMethodMatcherPointcut;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.beans.factory.ObjectProvider;
import com.hackathon.retail.service.GameStateService;
import org.springframework.core.Ordered;
import org.springframework.core.annotation.AnnotatedElementUtils;
import org.springframework.web.context.request.RequestContextHolder;
import org.springframework.web.context.request.ServletRequestAttributes;

import java.lang.reflect.Method;
import io.micrometer.core.instrument.Metrics;
import java.util.concurrent.TimeUnit;
import org.slf4j.LoggerFactory;
import org.slf4j.Logger;
import org.slf4j.MDC;

@Configuration(proxyBeanMethods = false)
public class GameMutationConfiguration {
    private static final Logger log = LoggerFactory.getLogger(GameMutationConfiguration.class);
    @Bean
    static DefaultPointcutAdvisor gameMutationAdvisor(GameLifecycle lifecycle,
            ObjectProvider<GameStateService> games) {
        var pointcut = new StaticMethodMatcherPointcut() {
            @Override public boolean matches(Method method, Class<?> targetClass) {
                return AnnotatedElementUtils.hasAnnotation(
                    AopUtils.getMostSpecificMethod(method, targetClass), GameMutation.class);
            }
        };
        MethodInterceptor interceptor = invocation -> {
            long expected = lifecycle.generation();
            if (RequestContextHolder.getRequestAttributes() instanceof ServletRequestAttributes attributes) {
                Object captured = attributes.getRequest().getAttribute(GameLifecycle.REQUEST_GENERATION);
                if (captured instanceof Long value) expected = value;
            }
            boolean tick = invocation.getMethod().getName().equals("tick") || invocation.getMethod().getName().equals("auctionTick");
            try (var context = tick ? DiagnosticContext.open() : null) {
                var game = tick ? games.getIfAvailable() : null;
                if (game != null) {
                    Long gameId = game.getActiveGameId();
                    MDC.put("game", gameId == null ? "none" : String.valueOf(gameId));
                    MDC.put("tick", String.valueOf(game.getCurrentTick()));
                    MDC.put("team", "game-loop");
                }
                long started = System.nanoTime();
                try { return lifecycle.mutate(expected, invocation::proceed); }
                finally {
                    if (tick) {
                        if (game != null) MDC.put("tick", String.valueOf(game.getCurrentTick()));
                        long duration = System.nanoTime() - started;
                        Metrics.timer("game.tick.duration", "kind", invocation.getMethod().getName()).record(duration, TimeUnit.NANOSECONDS);
                        if (duration >= 500_000_000L) DiagnosticLog.sampled(log,
                            "game.tick.slow", "kind={} elapsedMs={} includesLockWait=true", invocation.getMethod().getName(), duration / 1_000_000);
                    }
                }
            }
        };
        var advisor = new DefaultPointcutAdvisor(pointcut, interceptor);
        // Transaction advice is innermost: unlock only after commit/rollback completes.
        advisor.setOrder(Ordered.HIGHEST_PRECEDENCE + 100);
        return advisor;
    }
}
