package com.hackathon.retail.config;

import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.GameStateService;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.security.config.annotation.web.builders.HttpSecurity;
import org.springframework.security.config.annotation.web.configuration.EnableWebSecurity;
import org.springframework.security.web.SecurityFilterChain;
import org.springframework.security.web.authentication.UsernamePasswordAuthenticationFilter;
import org.springframework.core.env.Environment;
import org.springframework.core.env.Profiles;

@Configuration
@EnableWebSecurity
public class SecurityConfig {
    @Bean
    public SecurityFilterChain securedFilterChain(HttpSecurity http,
                                                   TeamRepository teamRepository,
                                                   GameStateService game, GameLifecycle lifecycle, AuctionBidLimiter limiter,
                                                   SecurityProperties properties, RequestRateLimiter requests, Environment environment,
                                                   @Value("${admin.secret}") String adminSecret) throws Exception {
        boolean developmentCredentials = environment.acceptsProfiles(Profiles.of("local", "test"));
        if (!developmentCredentials) CredentialPolicy.requireAdminSecret(adminSecret);
        http.csrf(c -> c.disable())
            .headers(headers -> headers.frameOptions(frame -> frame.deny()))
            .authorizeHttpRequests(a -> a
                .requestMatchers("/metrics", "/metrics/**").hasRole("ADMIN")
                .requestMatchers("/generator", "/generator/**").denyAll()
                .requestMatchers("/health", "/actuator/**", "/admin/**", "/player/**", "/map-renderer/**").permitAll()
                .anyRequest().authenticated())
            .addFilterBefore(new AdminSecretFilter(adminSecret, requests, properties), UsernamePasswordAuthenticationFilter.class)
            .addFilterBefore(new JsonBodyLimitFilter(properties.getMaxJsonBytes()), AdminSecretFilter.class)
            .addFilterBefore(new GameRequestContextFilter(lifecycle, game), JsonBodyLimitFilter.class)
            .addFilterAfter(new ApiKeyFilter(teamRepository, adminSecret, requests, properties, developmentCredentials), GameRequestContextFilter.class)
            .addFilterAfter(new AuthenticatedRequestLimitFilter(requests, properties), ApiKeyFilter.class)
            .addFilterAfter(new AuctionBidFilter(teamRepository, game, lifecycle, limiter), ApiKeyFilter.class);
        return http.build();
    }

}
