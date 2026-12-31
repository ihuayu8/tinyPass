package docker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// prepareGitSSHKey writes a temporary SSH private key with strict 0600 permissions
// and returns the GIT_SSH_COMMAND env entry + cleanup function.
func prepareGitSSHKey(sshKey string) (string, func(), error) {
	trimmed := strings.TrimSpace(sshKey)
	if trimmed == "" {
		return "", func() {}, nil
	}
	if !strings.HasSuffix(trimmed, "\n") {
		trimmed += "\n"
	}
	tmpFile, err := os.CreateTemp("", "tinypass-git-ssh-*")
	if err != nil {
		return "", func() {}, err
	}
	keyPath := tmpFile.Name()
	if err := os.Chmod(keyPath, 0o600); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(keyPath)
		return "", func() {}, err
	}
	if _, err := tmpFile.WriteString(trimmed); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(keyPath)
		return "", func() {}, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(keyPath)
		return "", func() {}, err
	}
	// Quote path safely for sh -c invoked by git
	safePath := strings.ReplaceAll(keyPath, `\`, `/`)
	sshCmd := fmt.Sprintf("GIT_SSH_COMMAND=ssh -i '%s' -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null", safePath)
	return sshCmd, func() { _ = os.Remove(keyPath) }, nil
}

// DetectAndGenerateDockerfile inspects a source directory and generates a clean
// production Dockerfile when a repository has no Dockerfile (zero-config buildpack).
func DetectAndGenerateDockerfile(dir string) (framework string, content string, err error) {
	hasFile := func(name string) bool {
		info, serr := os.Stat(filepath.Join(dir, name))
		return serr == nil && !info.IsDir()
	}

	// 1. Node.js / Next.js / Vite / SPA
	if hasFile("package.json") {
		raw, rerr := os.ReadFile(filepath.Join(dir, "package.json"))
		if rerr == nil {
			var pkg struct {
				Scripts         map[string]string `json:"scripts"`
				Dependencies    map[string]string `json:"dependencies"`
				DevDependencies map[string]string `json:"devDependencies"`
			}
			_ = json.Unmarshal(raw, &pkg)
			hasDep := func(k string) bool {
				return pkg.Dependencies[k] != "" || pkg.DevDependencies[k] != ""
			}
			installCmd := "npm ci || npm install"
			buildCmd := "npm run build"
			startCmd := `["npm", "start"]`
			copyLock := "COPY package*.json ./"
			if hasFile("pnpm-lock.yaml") {
				copyLock = "COPY package.json pnpm-lock.yaml ./"
				installCmd = "corepack enable && pnpm install --frozen-lockfile"
				buildCmd = "pnpm run build"
				startCmd = `["pnpm", "start"]`
			} else if hasFile("yarn.lock") {
				copyLock = "COPY package.json yarn.lock ./"
				installCmd = "corepack enable && yarn install --frozen-lockfile"
				buildCmd = "yarn build"
				startCmd = `["yarn", "start"]`
			}

			if hasDep("next") {
				return "Next.js", fmt.Sprintf(`FROM node:22-alpine
WORKDIR /app
%s
RUN %s
COPY . .
ENV NODE_ENV=production
RUN %s
EXPOSE 3000
CMD %s
`, copyLock, installCmd, buildCmd, startCmd), nil
			}

			isStaticFrontend := (hasDep("vite") || hasDep("react-scripts") || hasDep("@vue/cli-service") || hasDep("astro")) && pkg.Scripts["build"] != "" && pkg.Scripts["start"] == ""
			if isStaticFrontend {
				outDir := "dist"
				if hasDep("react-scripts") {
					outDir = "build"
				}
				return "Vite / Static SPA", fmt.Sprintf(`FROM node:22-alpine AS builder
WORKDIR /app
%s
RUN %s
COPY . .
RUN %s

FROM nginx:alpine
COPY --from=builder /app/%s /usr/share/nginx/html
RUN printf 'server { listen 80; root /usr/share/nginx/html; index index.html; location / { try_files $uri $uri/ /index.html; } }\n' > /etc/nginx/conf.d/default.conf
EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
`, copyLock, installCmd, buildCmd, outDir), nil
			}

			buildLine := ""
			if pkg.Scripts["build"] != "" {
				buildLine = "RUN " + buildCmd + "\n"
			}
			if pkg.Scripts["start"] == "" {
				switch {
				case hasFile("server.js"):
					startCmd = `["node", "server.js"]`
				case hasFile("index.js"):
					startCmd = `["node", "index.js"]`
				case hasFile("dist/index.js"):
					startCmd = `["node", "dist/index.js"]`
				default:
					startCmd = `["node", "."]`
				}
			}
			return "Node.js", fmt.Sprintf(`FROM node:22-alpine
WORKDIR /app
%s
RUN %s
COPY . .
%sENV NODE_ENV=production
EXPOSE 3000
CMD %s
`, copyLock, installCmd, buildLine, startCmd), nil
		}
	}

	// 2. Go
	if hasFile("go.mod") {
		mainTarget := "."
		if entries, err := os.ReadDir(filepath.Join(dir, "cmd")); err == nil && len(entries) > 0 {
			for _, e := range entries {
				if e.IsDir() {
					mainTarget = "./cmd/" + e.Name()
					break
				}
			}
		}
		return "Go", fmt.Sprintf(`FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app %s

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/app /app/app
EXPOSE 8080
CMD ["/app/app"]
`, mainTarget), nil
	}

	// 3. Python
	if hasFile("requirements.txt") || hasFile("pyproject.toml") {
		install := "COPY requirements.txt ./\nRUN pip install --no-cache-dir -r requirements.txt"
		reqText := ""
		if hasFile("requirements.txt") {
			if b, rerr := os.ReadFile(filepath.Join(dir, "requirements.txt")); rerr == nil {
				reqText = strings.ToLower(string(b))
			}
		} else {
			install = "COPY pyproject.toml ./\nRUN pip install --no-cache-dir ."
		}
		cmd := `["python", "main.py"]`
		switch {
		case hasFile("manage.py"):
			cmd = `["python", "manage.py", "runserver", "0.0.0.0:8000"]`
		case strings.Contains(reqText, "uvicorn") && hasFile("main.py"):
			cmd = `["uvicorn", "main:app", "--host", "0.0.0.0", "--port", "8000"]`
		case strings.Contains(reqText, "uvicorn") && hasFile("app.py"):
			cmd = `["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "8000"]`
		case strings.Contains(reqText, "gunicorn") && hasFile("app.py"):
			cmd = `["gunicorn", "-b", "0.0.0.0:8000", "app:app"]`
		case hasFile("app.py"):
			cmd = `["python", "app.py"]`
		}
		return "Python", fmt.Sprintf(`FROM python:3.12-slim
WORKDIR /app
%s
COPY . .
EXPOSE 8000
CMD %s
`, install, cmd), nil
	}

	// 4. Java (Maven / Gradle)
	if hasFile("pom.xml") {
		return "Java (Maven)", `FROM maven:3.9-eclipse-temurin-21 AS builder
WORKDIR /src
COPY pom.xml .
RUN mvn -B -q dependency:go-offline || true
COPY . .
RUN mvn -B -DskipTests package

FROM eclipse-temurin:21-jre-alpine
WORKDIR /app
COPY --from=builder /src/target/*.jar /app/app.jar
EXPOSE 8080
CMD ["java", "-jar", "/app/app.jar"]
`, nil
	}
	if hasFile("build.gradle") || hasFile("build.gradle.kts") {
		return "Java (Gradle)", `FROM gradle:8-jdk21 AS builder
WORKDIR /src
COPY . .
RUN gradle --no-daemon build -x test

FROM eclipse-temurin:21-jre-alpine
WORKDIR /app
COPY --from=builder /src/build/libs/*.jar /app/app.jar
EXPOSE 8080
CMD ["java", "-jar", "/app/app.jar"]
`, nil
	}

	// 5. Rust
	if hasFile("Cargo.toml") {
		return "Rust", `FROM rust:1.83-alpine AS builder
RUN apk add --no-cache musl-dev
WORKDIR /src
COPY . .
RUN cargo build --release && cp $(find target/release -maxdepth 1 -type f -executable | head -n 1) /out-app

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out-app /app/app
EXPOSE 8080
CMD ["/app/app"]
`, nil
	}

	// 6. PHP
	if hasFile("composer.json") || hasFile("index.php") {
		return "PHP", `FROM php:8.3-apache
WORKDIR /var/www/html
COPY . .
EXPOSE 80
`, nil
	}

	// 7. Static HTML
	if hasFile("index.html") {
		return "Static HTML", `FROM nginx:alpine
COPY . /usr/share/nginx/html
EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
`, nil
	}

	return "", "", fmt.Errorf("未检测到 Dockerfile，且无法自动识别项目框架（支持 Node.js/Next.js/Vite/Go/Python/Java/Rust/PHP/静态站点），请提供 Dockerfile 或安装 Nixpacks")
}
