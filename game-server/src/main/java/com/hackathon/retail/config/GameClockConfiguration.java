package com.hackathon.retail.config;

import java.time.Clock;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

/** Wall-clock time in production; simulations supply their clock from test sources only. */
@Configuration(proxyBeanMethods = false)
public class GameClockConfiguration {
    @Bean
    public Clock gameClock() {
        return Clock.systemUTC();
    }
}
