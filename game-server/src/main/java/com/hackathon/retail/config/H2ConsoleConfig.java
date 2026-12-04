package com.hackathon.retail.config;

import org.h2.tools.Server;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.Profile;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;

import java.sql.SQLException;

@Configuration
@Profile("local")
@ConditionalOnProperty(name = "development.h2-console-enabled", havingValue = "true")
public class H2ConsoleConfig {

    @Bean(initMethod = "start", destroyMethod = "stop")
    public Server h2WebServer() throws SQLException {
        return Server.createWebServer("-web", "-webPort", "8082");
    }
}
