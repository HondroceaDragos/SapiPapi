package com.hackathon.retail.config;

import org.springframework.context.annotation.Configuration;
import org.springframework.web.servlet.config.annotation.ResourceHandlerRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

@Configuration
public class WebConfig implements WebMvcConfigurer {
    @Override
    public void addResourceHandlers(ResourceHandlerRegistry registry) {
        registry.addResourceHandler("/map-renderer/**")
            .addResourceLocations("file:../map-renderer/", "classpath:/static/map-renderer/");
        // Local dev (cwd = game-server/): serve the source folder live.
        // Prod/jar: the Maven build copies player-console into classpath:/static/player.
        registry.addResourceHandler("/player/**")
            .addResourceLocations("file:../player-console/", "classpath:/static/player/");
    }
}
