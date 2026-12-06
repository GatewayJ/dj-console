import bundleURL from "swagger-ui-dist/swagger-ui-bundle.js?url";
import "swagger-ui-dist/swagger-ui.css";

const script = document.createElement("script");
script.src = bundleURL;
script.onload = () => window.SwaggerUIBundle({
  dom_id: "#swagger-ui",
  url: "/swagger/openapi.json",
  validatorUrl: null,
  deepLinking: true,
  docExpansion: "none",
  defaultModelsExpandDepth: -1,
});
document.head.append(script);
