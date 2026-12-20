package main

import "testing"

func TestGLMFreeRouting(t *testing.T) {
	old := modelName
	defer func() { modelName = old }()
	_, modelName = extractModel("[ORCH_MODEL: z-ai/glm-5.3:free] test")
	if !allowedModels[modelName] || modelForRole("coder") != "z-ai/glm-5.3:free" || modelForRole("reviewer") != glmFreeModel {
		t.Fatal("GLM routing")
	}
}
