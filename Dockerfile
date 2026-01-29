FROM golang:1.22-bullseye

# установим системные зависимости и yt-dlp
RUN apt-get update && apt-get install -y ffmpeg python3 python3-pip && pip3 install yt-dlp && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /tgbot

CMD ["/tgbot"]
