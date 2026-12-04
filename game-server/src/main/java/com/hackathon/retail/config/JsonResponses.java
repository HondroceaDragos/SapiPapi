package com.hackathon.retail.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.util.LinkedHashMap;

final class JsonResponses {
    private static final ObjectMapper MAPPER = new ObjectMapper();
    private JsonResponses() {}
    static void error(HttpServletResponse response, int status, String code, String message) throws IOException {
        response.setStatus(status); response.setContentType("application/json");
        response.setCharacterEncoding("UTF-8");
        var body = new LinkedHashMap<String, String>();
        if (code != null) body.put("code", code);
        body.put("error", message); MAPPER.writeValue(response.getWriter(), body);
    }
}
