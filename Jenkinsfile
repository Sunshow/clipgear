pipeline {
    agent any

    environment {
        // Docker Hub 配置
        DOCKER_REGISTRY = "docker.io"
        DOCKER_REPOSITORY = 'sunshow/clipgear'
        DOCKER_TAG = "${env.DOCKER_TAG ?: 'latest'}"

        // Jenkins 凭据 ID (Docker Hub)
        DOCKER_CREDENTIALS_ID = "dockerhub-sunshow"

        // Dockerfile 路径
        DOCKERFILE_PATH = 'Dockerfile'
    }

    stages {
        stage('Checkout') {
            steps {
                script {
                    echo "=========================================="
                    echo "Starting ClipGear Server Docker Build Pipeline"
                    echo "Docker Registry: Docker Hub"
                    echo "Docker Image: ${env.DOCKER_REPOSITORY}:${env.DOCKER_TAG}"
                    echo "Dockerfile: ${env.DOCKERFILE_PATH}"
                    echo "=========================================="
                }
            }
        }

        stage('Build and Push Docker Image') {
            steps {
                script {
                    def fullImageName = "${env.DOCKER_REPOSITORY}:${env.DOCKER_TAG}"

                    echo "Building and pushing Docker image: ${fullImageName}"

                    def buildAndPush = {
                        sh """
                            docker buildx build \
                              --no-cache \
                              --push \
                              --platform linux/amd64 \
                              -f ${env.DOCKERFILE_PATH} \
                              -t ${fullImageName} \
                              .
                        """
                        echo "Docker image built and pushed successfully: ${fullImageName}"
                    }

                    if (env.DOCKER_CREDENTIALS_ID?.trim()) {
                        echo "Using Docker Hub credentials"
                        withCredentials([usernamePassword(
                                credentialsId: env.DOCKER_CREDENTIALS_ID,
                                usernameVariable: 'DOCKER_USERNAME',
                                passwordVariable: 'DOCKER_PASSWORD'
                        )]) {
                            sh """
                                echo \$DOCKER_PASSWORD | docker login -u \$DOCKER_USERNAME --password-stdin
                            """
                            buildAndPush()
                        }
                    } else {
                        echo "No credentials configured, skipping push"
                    }
                }
            }
        }

        stage('Cleanup') {
            steps {
                script {
                    echo "Cleaning up dangling images only..."
                    sh """
                        docker image prune -f || true
                    """
                    echo "Cleanup completed"
                }
            }
        }
    }

    post {
        always {
            script {
                if (env.DOCKER_CREDENTIALS_ID?.trim()) {
                    sh 'docker logout || true'
                }
            }
        }

        success {
            echo "=========================================="
            echo "Pipeline executed successfully!"
            echo "Docker image: ${env.DOCKER_REPOSITORY}:${env.DOCKER_TAG}"
            echo "=========================================="
        }

        failure {
            echo "=========================================="
            echo "Pipeline failed! Please check the console output for details."
            echo "=========================================="
        }
    }
}
